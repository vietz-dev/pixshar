package bootstrap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"

	qrcode "github.com/skip2/go-qrcode"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/webtest"
	"pixshar-go/bootstrap"
	"pixshar-go/pixshar"
)

type memoryMailer struct {
	mu       sync.Mutex
	messages []pixshar.MailMessage
}

func (m *memoryMailer) Send(_ context.Context, msg pixshar.MailMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, msg)
	return nil
}

func (m *memoryMailer) latest(kind, to string) (pixshar.MailMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Kind == kind && m.messages[i].To == to {
			return m.messages[i], true
		}
	}
	return pixshar.MailMessage{}, false
}

func extractToken(t *testing.T, actionURL string) string {
	t.Helper()
	u, err := url.Parse(actionURL)
	if err != nil {
		t.Fatalf("parse actionURL %q: %v", actionURL, err)
	}
	token := u.Query().Get("token")
	if token == "" {
		t.Fatalf("missing token in %q", actionURL)
	}
	return token
}

func TestHostedProductionRouterLifecycleAndIsolation(t *testing.T) {
	if os.Getenv("PIXSHAR_WORKER_TEST") == "" {
		t.Skip("set PIXSHAR_WORKER_TEST=1 to run DB-backed production-router isolation tests")
	}
	ctx := context.Background()
	mailer := &memoryMailer{}
	adminEmail := "superadmin-" + pixshar.ID()[:8] + "@example.com"
	adminPass := "superadmin-pass-123"
	rawEnv := map[string]string{
		"APP_KEY":                 "base64:dGVzdC1vbmx5LWtleS1mb3ItcGl4c2hhci0wMDAwMDA=",
		"SESSION_DRIVER":          "memory",
		"CACHE_STORE":             "memory",
		"DATABASE_URL":            os.Getenv("DATABASE_URL"),
		"BETTER_AUTH_SECRET":      "disposable-hosted-isolation-secret-32b",
		"APP_URL":                 "http://pixshar-51a9.localhost:38100",
		"GALLERY_ENCRYPTION_KEY":  "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT":             os.Getenv("S3_ENDPOINT"),
		"S3_ACCESS_KEY":           os.Getenv("S3_ACCESS_KEY"),
		"S3_SECRET_KEY":           os.Getenv("S3_SECRET_KEY"),
		"S3_BUCKET":               os.Getenv("S3_BUCKET"),
		"S3_REGION":               "us-east-1",
		"PIXSHAR_SECURE_COOKIES":  "false",
		"PIXSHAR_HOSTED_MODE":     "true",
		"PIXSHAR_MAIL_OUTBOX_DIR": t.TempDir(),
		"ADMIN_EMAIL":             adminEmail,
		"ADMIN_PASSWORD":          adminPass,
	}
	env := config.NewEnv(rawEnv)
	app := pixshar.New(env)
	if app.DB == nil {
		t.Fatalf("database unavailable: %v", app.Check())
	}
	t.Cleanup(app.DB.Close)
	app.Mail = mailer
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}

	client := laraveltest.New(t, bootstrap.Options(env, app), laraveltest.Env(rawEnv))

	doReq := func(ip, method, path, cookie string, body any) *webtest.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequest(method, app.Origin+path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		req.RemoteAddr = ip + ":12345"
		req.Header.Set("Origin", app.Origin)
		req.Header.Set("Content-Type", "application/json")
		if cookie != "" {
			req.Header.Set("Cookie", cookie)
		}
		return client.Do(req)
	}

	cookieFrom := func(res *webtest.Response) string {
		var parts []string
		for _, line := range res.Header.Values("Set-Cookie") {
			pair, _, _ := strings.Cut(line, ";")
			if pair != "" && !strings.HasSuffix(pair, "=") {
				parts = append(parts, pair)
			}
		}
		return strings.Join(parts, "; ")
	}

	ownerAEmail := "owner-a-" + pixshar.ID()[:8] + "@example.de"
	ownerBEmail := "owner-b-" + pixshar.ID()[:8] + "@example.de"
	passA := "owner-a-pass-123"
	passB := "owner-b-pass-123"

	// Exercise ADMIN_EMAIL reservation before Seed so the reservation guard itself is tested.
	res := doReq("10.0.0.1", "POST", "/api/auth/sign-up/email", "", pixshar.Object{
		"email": adminEmail, "name": "Attacker",
	})
	if res.Status != 201 {
		t.Fatalf("reserved admin email signup status = %d body = %s", res.Status, res.Body)
	}
	if _, sent := mailer.latest("verify-email", adminEmail); sent {
		t.Fatal("verification email must not be sent for reserved ADMIN_EMAIL")
	}
	var reservedCount int
	if err := app.DB.QueryRow(ctx, `SELECT count(*) FROM "user" WHERE email=$1`, adminEmail).Scan(&reservedCount); err != nil {
		t.Fatal(err)
	}
	if reservedCount != 0 {
		t.Fatalf("reserved ADMIN_EMAIL created %d user rows before Seed", reservedCount)
	}
	if err := app.Seed(ctx); err != nil {
		t.Fatal(err)
	}

	// 2. Signup Owner A (no password stored before mailbox proof) -> GET verify is non-mutating -> POST verify sets password -> sign-in
	res = doReq("10.0.0.2", "POST", "/api/auth/sign-up/email", "", pixshar.Object{
		"email": ownerAEmail, "name": "Owner A",
	})
	if res.Status != 201 {
		t.Fatalf("signup A status = %d body = %s", res.Status, res.Body)
	}
	// Before mailbox proof, no credential exists so sign-in must fail with 401
	res = doReq("10.0.0.3", "POST", "/api/auth/sign-in/email", "", pixshar.Object{
		"email": ownerAEmail, "password": passA,
	})
	if res.Status != 401 {
		t.Fatalf("signin before email proof status = %d, want 401", res.Status)
	}

	verifyMsg, ok := mailer.latest("verify-email", ownerAEmail)
	if !ok {
		t.Fatal("verification email not sent for Owner A")
	}
	verifyToken := extractToken(t, verifyMsg.ActionURL)
	// GET verify-email must be non-mutating: repeated previews leave the owner unverified and credential-free.
	if r := doReq("10.0.0.4", "GET", "/api/auth/verify-email?token="+verifyToken, "", nil); r.Status != 200 {
		t.Fatalf("first GET verify-email status = %d, want 200", r.Status)
	}
	if r := doReq("10.0.0.4", "GET", "/api/auth/verify-email?token="+verifyToken, "", nil); r.Status != 200 {
		t.Fatalf("second GET verify-email status = %d, want 200", r.Status)
	}
	var verifiedBefore bool
	var credCountBefore int
	if err := app.DB.QueryRow(ctx, `SELECT u."emailVerified", (SELECT count(*) FROM account a WHERE a."userId"=u.id AND a."providerId"='credential') FROM "user" u WHERE u.email=$1`, ownerAEmail).Scan(&verifiedBefore, &credCountBefore); err != nil {
		t.Fatal(err)
	}
	if verifiedBefore || credCountBefore != 0 {
		t.Fatalf("GET verify-email mutated account state: verified=%v credentials=%d", verifiedBefore, credCountBefore)
	}
	if r := doReq("10.0.0.5", "POST", "/api/auth/verify-email", "", pixshar.Object{"token": verifyToken, "password": passA}); r.Status != 200 {
		t.Fatalf("POST verify email status = %d body = %s", r.Status, r.Body)
	}
	var verifiedAfter bool
	var credCountAfter int
	if err := app.DB.QueryRow(ctx, `SELECT u."emailVerified", (SELECT count(*) FROM account a WHERE a."userId"=u.id AND a."providerId"='credential') FROM "user" u WHERE u.email=$1`, ownerAEmail).Scan(&verifiedAfter, &credCountAfter); err != nil {
		t.Fatal(err)
	}
	if !verifiedAfter || credCountAfter != 1 {
		t.Fatalf("POST verify-email did not activate owner: verified=%v credentials=%d", verifiedAfter, credCountAfter)
	}
	// Reusing the single-use verification token must fail
	if r := doReq("10.0.0.6", "POST", "/api/auth/verify-email", "", pixshar.Object{"token": verifyToken, "password": "other-password-123"}); r.Status != 400 {
		t.Fatalf("reused verification token status = %d, want 400", r.Status)
	}

	res = doReq("10.0.0.7", "POST", "/api/auth/sign-in/email", "", pixshar.Object{
		"email": ownerAEmail, "password": passA,
	})
	if res.Status != 200 {
		t.Fatalf("verified signin A status = %d", res.Status)
	}
	cookieA := cookieFrom(res)

	// 3. Seed must refuse to promote an existing OWNER account
	collideApp := pixshar.New(env.With(map[string]string{"ADMIN_EMAIL": ownerAEmail, "ADMIN_PASSWORD": "other-password-123"}))
	t.Cleanup(collideApp.DB.Close)
	if err := collideApp.Seed(ctx); err == nil {
		t.Fatal("expected Seed to refuse promoting an existing OWNER account")
	}

	// 4. Password reset revokes prior session, rejects unknown tokens, and is single-use
	if r := doReq("10.0.0.8", "POST", "/api/auth/reset-password", "", pixshar.Object{
		"token": strings.Repeat("a", 64), "newPassword": "new-pass-1234",
	}); r.Status != 400 {
		t.Fatalf("unknown reset token status = %d, want 400", r.Status)
	}
	if r := doReq("10.0.0.9", "POST", "/api/auth/request-password-reset", "", pixshar.Object{"email": ownerAEmail}); r.Status != 200 {
		t.Fatalf("request reset status = %d", r.Status)
	}
	resetMsg, ok := mailer.latest("reset-password", ownerAEmail)
	if !ok {
		t.Fatal("reset email not sent for Owner A")
	}
	resetToken := extractToken(t, resetMsg.ActionURL)
	newPassA := "owner-a-new-pass-456"
	if r := doReq("10.0.0.10", "POST", "/api/auth/reset-password", "", pixshar.Object{"token": resetToken, "newPassword": newPassA}); r.Status != 200 {
		t.Fatalf("reset password status = %d", r.Status)
	}
	if r := doReq("10.0.0.11", "GET", "/api/events", cookieA, nil); r.Status != 401 {
		t.Fatalf("old session after password reset status = %d, want 401", r.Status)
	}
	if r := doReq("10.0.0.12", "POST", "/api/auth/reset-password", "", pixshar.Object{"token": resetToken, "newPassword": "another-pass-789"}); r.Status != 400 {
		t.Fatalf("reused reset token status = %d, want 400", r.Status)
	}
	res = doReq("10.0.0.13", "POST", "/api/auth/sign-in/email", "", pixshar.Object{"email": ownerAEmail, "password": newPassA})
	if res.Status != 200 {
		t.Fatalf("signin with new password status = %d", res.Status)
	}
	cookieA = cookieFrom(res)

	// 5. Signup & verify Owner B (sets password on verified email step)
	if r := doReq("10.0.0.14", "POST", "/api/auth/sign-up/email", "", pixshar.Object{"email": ownerBEmail, "name": "Owner B"}); r.Status != 201 {
		t.Fatalf("signup B status = %d", r.Status)
	}
	verifyMsgB, ok := mailer.latest("verify-email", ownerBEmail)
	if !ok {
		t.Fatal("verification email not sent for Owner B")
	}
	if r := doReq("10.0.0.15", "POST", "/api/auth/verify-email", "", pixshar.Object{"token": extractToken(t, verifyMsgB.ActionURL), "password": passB}); r.Status != 200 {
		t.Fatalf("verify B status = %d body = %s", r.Status, r.Body)
	}
	res = doReq("10.0.0.16", "POST", "/api/auth/sign-in/email", "", pixshar.Object{"email": ownerBEmail, "password": passB})
	if res.Status != 200 {
		t.Fatalf("signin B status = %d", res.Status)
	}
	cookieB := cookieFrom(res)

	// 6. Owner A creates a DRAFT album -> guests blocked (404) -> publish -> guest unlock + exact QR PNG check
	slugA := "owner-a-album-" + pixshar.ID()[:8]
	res = doReq("10.0.0.17", "POST", "/api/events", cookieA, pixshar.Object{
		"name": "Owner A Wedding", "slug": slugA, "password": "secret-gallery-pass", "status": "DRAFT",
	})
	if res.Status != 201 {
		t.Fatalf("create draft album status = %d", res.Status)
	}
	var eventA pixshar.Object
	_ = json.Unmarshal([]byte(res.Body), &eventA)
	eventAID := eventA["id"].(string)
	t.Cleanup(func() { _, _ = app.DB.Exec(ctx, "DELETE FROM event WHERE id=$1", eventAID) })

	if r := doReq("10.0.0.18", "GET", "/api/gallery/"+slugA+"/info", "", nil); r.Status != 404 {
		t.Fatalf("draft gallery info status = %d, want 404", r.Status)
	}
	if r := doReq("10.0.0.19", "POST", "/api/gallery/"+slugA+"/unlock", "", pixshar.Object{"password": "secret-gallery-pass"}); r.Status != 404 {
		t.Fatalf("draft gallery unlock status = %d, want 404", r.Status)
	}

	slugAUpdated := slugA + "-live"
	if r := doReq("10.0.0.20", "PATCH", "/api/events/"+eventAID, cookieA, pixshar.Object{"slug": slugAUpdated, "status": "READY"}); r.Status != 200 {
		t.Fatalf("publish draft status = %d body = %s", r.Status, r.Body)
	}
	unlockRes := doReq("10.0.0.21", "POST", "/api/gallery/"+slugAUpdated+"/unlock", "", pixshar.Object{"password": "secret-gallery-pass"})
	if unlockRes.Status != 200 {
		t.Fatalf("published gallery unlock status = %d, want 200", unlockRes.Status)
	}
	guestCookieA := cookieFrom(unlockRes)

	// Verify GET /api/events/{id}/qr PNG bytes match exact password-free gallery URL encoding
	qrRes := doReq("10.0.0.22", "GET", "/api/events/"+eventAID+"/qr", cookieA, nil)
	if qrRes.Status != 200 || qrRes.Header.Get("Content-Type") != "image/png" {
		t.Fatalf("owner A QR status = %d content-type = %q", qrRes.Status, qrRes.Header.Get("Content-Type"))
	}
	expectedQR, err := qrcode.Encode(app.Origin+"/gallery/"+slugAUpdated, qrcode.Medium, 512)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal([]byte(qrRes.Body), expectedQR) {
		t.Fatal("QR PNG bytes did not match exact password-free gallery URL payload")
	}

	// Insert a photo in Owner A's album and create an album for Owner B to test foreign photo ID isolation
	photoAID := pixshar.ID()
	if _, err := app.DB.Exec(ctx, `INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,"uploadedBy","createdAt","updatedAt")
        VALUES ($1,$2,$3,$4,$5,'PROCESSED','ADMIN',now(),now())`,
		photoAID, eventAID, eventAID+"/"+photoAID+"/original.jpg", eventAID+"/"+photoAID+"/display.jpg", eventAID+"/"+photoAID+"/thumb.jpg"); err != nil {
		t.Fatal(err)
	}
	res = doReq("10.0.0.23", "POST", "/api/events", cookieB, pixshar.Object{
		"name": "Owner B Album", "slug": "owner-b-album-" + pixshar.ID()[:8], "password": "b-pass",
	})
	if res.Status != 201 {
		t.Fatalf("create event B status = %d", res.Status)
	}
	var eventB pixshar.Object
	_ = json.Unmarshal([]byte(res.Body), &eventB)
	eventBID := eventB["id"].(string)
	t.Cleanup(func() { _, _ = app.DB.Exec(ctx, "DELETE FROM event WHERE id=$1", eventBID) })

	// 7. Cross-tenant isolation across ALL production routes (including uploads, SSE streams, single-photo delete, backfill start)
	listBRes := doReq("10.0.0.24", "GET", "/api/events", cookieB, nil)
	if listBRes.Status != 200 {
		t.Fatalf("owner B list status = %d", listBRes.Status)
	}
	var listB []pixshar.Object
	_ = json.Unmarshal([]byte(listBRes.Body), &listB)
	if len(listB) != 1 || listB[0]["id"] != eventBID {
		t.Fatalf("owner B list leaked another tenant's events: %+v", listB)
	}

	// Foreign photo ID inside Owner B's own authorized event must return 404
	if r := doReq("10.0.0.25", "GET", "/api/events/"+eventBID+"/photos/"+photoAID+"/download", cookieB, nil); r.Status != 404 {
		t.Fatalf("foreign photo download in own event status = %d, want 404", r.Status)
	}
	if r := doReq("10.0.0.26", "DELETE", "/api/events/"+eventBID+"/photos/"+photoAID, cookieB, nil); r.Status != 404 {
		t.Fatalf("foreign photo delete in own event status = %d, want 404", r.Status)
	}

	crossTenantCalls := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/events/" + eventAID, nil},
		{"GET", "/api/events/" + eventAID + "/preview", nil},
		{"PATCH", "/api/events/" + eventAID, pixshar.Object{"name": "Hijacked"}},
		{"PATCH", "/api/events/" + eventAID + "/password", pixshar.Object{"password": "hijacked"}},
		{"GET", "/api/events/" + eventAID + "/qr", nil},
		{"DELETE", "/api/events/" + eventAID, nil},
		{"POST", "/api/upload/events/" + eventAID + "/photos/init", pixshar.Object{"files": []pixshar.Object{{"fileName": "a.jpg", "ext": "jpg", "contentType": "image/jpeg", "fileHash": strings.Repeat("0", 64), "size": 10}}}},
		{"POST", "/api/upload/events/" + eventAID + "/photos/complete", pixshar.Object{"photoIds": []string{photoAID}}},
		{"GET", "/api/upload/events/" + eventAID + "/photos/status", nil},
		{"GET", "/api/upload/events/" + eventAID + "/photos/status/stream", nil},
		{"GET", "/api/events/" + eventAID + "/photos/" + photoAID + "/download", nil},
		{"PATCH", "/api/events/" + eventAID + "/photos", pixshar.Object{"photoIds": []string{photoAID}, "photographerName": "x"}},
		{"DELETE", "/api/events/" + eventAID + "/photos", pixshar.Object{"photoIds": []string{photoAID}}},
		{"DELETE", "/api/events/" + eventAID + "/photos/" + photoAID, nil},
		{"POST", "/api/events/" + eventAID + "/photos/retry", nil},
		{"GET", "/api/events/" + eventAID + "/download/status", nil},
		{"GET", "/api/events/" + eventAID + "/download/status/stream", nil},
		{"POST", "/api/events/" + eventAID + "/download/build-now", nil},
		{"POST", "/api/events/" + eventAID + "/download/rebuild-all", nil},
		{"POST", "/api/events/" + eventAID + "/download/cancel", nil},
		{"GET", "/api/admin/backfill/status", nil},
		{"POST", "/api/admin/backfill/start", nil},
	}
	for _, tc := range crossTenantCalls {
		r := doReq("10.0.0.27", tc.method, tc.path, cookieB, tc.body)
		if r.Status != 403 {
			t.Fatalf("cross-tenant %s %s status = %d, want 403 (body=%s)", tc.method, tc.path, r.Status, r.Body)
		}
	}

	// 8. Hosted opt-out: disabling PIXSHAR_HOSTED_MODE immediately blocks owner sign-in & active owner sessions
	// while preserving seeded ADMIN and guest gallery access.
	app.HostedMode = false
	if r := doReq("10.0.0.28", "GET", "/api/events", cookieA, nil); r.Status != 401 {
		t.Fatalf("owner session after hosted opt-out status = %d, want 401", r.Status)
	}
	if r := doReq("10.0.0.29", "POST", "/api/auth/sign-in/email", "", pixshar.Object{"email": ownerAEmail, "password": newPassA}); r.Status != 401 {
		t.Fatalf("owner signin after hosted opt-out status = %d, want 401", r.Status)
	}
	// Guest gallery session still works when hosted mode is off
	if r := doReq("10.0.0.30", "GET", "/api/gallery/"+slugAUpdated, guestCookieA, nil); r.Status != 200 {
		t.Fatalf("guest gallery after hosted opt-out status = %d, want 200", r.Status)
	}
	// Seeded ADMIN still signs in and accesses backfill status when hosted mode is off
	adminLogin := doReq("10.0.0.31", "POST", "/api/auth/sign-in/email", "", pixshar.Object{"email": adminEmail, "password": adminPass})
	if adminLogin.Status != 200 {
		t.Fatalf("superadmin signin status = %d", adminLogin.Status)
	}
	if r := doReq("10.0.0.32", "GET", "/api/admin/backfill/status", cookieFrom(adminLogin), nil); r.Status != 200 {
		t.Fatalf("superadmin backfill status = %d, want 200", r.Status)
	}
}
