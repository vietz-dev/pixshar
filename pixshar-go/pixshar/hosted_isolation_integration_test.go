package pixshar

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

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/webtest"
)

type memoryMailer struct {
	mu       sync.Mutex
	messages []MailMessage
}

func (m *memoryMailer) Send(_ context.Context, msg MailMessage) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.messages = append(m.messages, msg)
	return nil
}

func (m *memoryMailer) latest(kind, to string) (MailMessage, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := len(m.messages) - 1; i >= 0; i-- {
		if m.messages[i].Kind == kind && m.messages[i].To == to {
			return m.messages[i], true
		}
	}
	return MailMessage{}, false
}

func hostedTestClient(t *testing.T, app *App) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{
		Services: func(*config.Env, *laravel.App) any { return app },
		Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
			r.Post("/auth/sign-up/email", SignUp)
			r.Post("/auth/send-verification-email", SendVerificationEmail)
			r.Get("/auth/verify-email", VerifyEmail)
			r.Post("/auth/verify-email", VerifyEmail)
			r.Post("/auth/request-password-reset", RequestPasswordReset)
			r.Post("/auth/reset-password", ResetPassword)
			r.Post("/auth/sign-in/email", SignIn)
			r.Get("/auth/get-session", GetSession)
			r.Post("/auth/sign-out", SignOut)
			r.Get("/events", Admin(Events))
			r.Post("/events", Admin(CreateEvent))
			r.Get("/events/{id}", Owner(EventDetail))
			r.Patch("/events/{id}", Owner(UpdateEvent))
			r.Get("/events/{id}/qr", Owner(EventQR))
			r.Delete("/events/{id}", Owner(DeleteEvent))
			r.Patch("/events/{id}/password", Owner(ChangeGalleryPassword))
			r.Get("/upload/events/{id}/photos/status", OwnerHidden(PhotoStatus))
			r.Get("/events/{id}/photos/{photo}/download", Owner(PhotoDownload))
			r.Patch("/events/{id}/photos", Owner(PhotoCredit))
			r.Delete("/events/{id}/photos", Owner(DeletePhotos))
			r.Post("/events/{id}/photos/retry", Owner(RetryPhotos))
			r.Get("/events/{id}/download/status", Owner(ArchiveStatus))
			r.Post("/events/{id}/download/build-now", Owner(QueueArchives(false)))
			r.Post("/events/{id}/download/rebuild-all", Owner(QueueArchives(true)))
			r.Post("/events/{id}/download/cancel", Owner(CancelArchives))
			r.Get("/gallery/{slug}/info", GalleryInfo)
			r.Post("/gallery/{slug}/unlock", Unlock)
			r.Get("/gallery/{slug}", Guest(Gallery))
			r.Get("/admin/backfill/status", SuperAdmin(BackfillStatus))
		}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": ""}))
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

func TestHostedOwnerLifecycleAndTenantIsolation(t *testing.T) {
	// Intent: PIXS-22 part 1 verified owner signup/sign-in/recovery, draft/share/QR without password, and cross-tenant isolation.
	if os.Getenv("PIXSHAR_WORKER_TEST") == "" {
		t.Skip("set PIXSHAR_WORKER_TEST=1 to run DB-backed hosted auth and isolation tests")
	}
	ctx := context.Background()
	mailer := &memoryMailer{}
	env := config.NewEnv(map[string]string{
		"DATABASE_URL":           os.Getenv("DATABASE_URL"),
		"BETTER_AUTH_SECRET":     "disposable-hosted-isolation-secret-32b",
		"APP_URL":                "http://pixshar-51a9.localhost:38100",
		"GALLERY_ENCRYPTION_KEY": "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		"S3_ENDPOINT":            os.Getenv("S3_ENDPOINT"),
		"S3_ACCESS_KEY":          os.Getenv("S3_ACCESS_KEY"),
		"S3_SECRET_KEY":          os.Getenv("S3_SECRET_KEY"),
		"S3_BUCKET":              os.Getenv("S3_BUCKET"),
		"S3_REGION":              "us-east-1",
		"PIXSHAR_SECURE_COOKIES": "false",
		"PIXSHAR_HOSTED_MODE":    "true",
		"PIXSHAR_MAIL_OUTBOX_DIR": t.TempDir(),
		"ADMIN_EMAIL":            "superadmin-" + ID()[:8] + "@example.com",
		"ADMIN_PASSWORD":         "superadmin-pass-123",
	})
	app := New(env)
	if app.DB == nil {
		t.Fatalf("database unavailable: %v", app.initErr)
	}
	t.Cleanup(app.DB.Close)
	app.Mail = mailer
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.Seed(ctx); err != nil {
		t.Fatal(err)
	}

	client := hostedTestClient(t, app)
	origin := map[string]string{"Origin": app.Origin, "Content-Type": "application/json"}

	ownerAEmail := "owner-a-" + ID()[:8] + "@example.de"
	ownerBEmail := "owner-b-" + ID()[:8] + "@example.de"
	passA := "owner-a-pass-123"
	passB := "owner-b-pass-123"

	doReq := func(method, path string, cookie string, body any) *webtest.Response {
		t.Helper()
		var buf bytes.Buffer
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
		}
		req, err := http.NewRequest(method, path, &buf)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range origin {
			req.Header.Set(k, v)
		}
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

	// 1. Signup Owner A -> unverified sign-in blocked -> verify -> sign-in succeeds
	res := doReq("POST", "/api/auth/sign-up/email", "", Object{"email": ownerAEmail, "password": passA, "name": "Owner A"})
	if res.Status != 201 {
		t.Fatalf("signup A status = %d body = %s", res.Status, res.Body)
	}
	// Wrong password must still return 401 (no email/verification enumeration)
	res = doReq("POST", "/api/auth/sign-in/email", "", Object{"email": ownerAEmail, "password": "wrong-password"})
	if res.Status != 401 {
		t.Fatalf("wrong password before verify status = %d, want 401", res.Status)
	}
	// Correct password before verification returns 403 EMAIL_NOT_VERIFIED
	res = doReq("POST", "/api/auth/sign-in/email", "", Object{"email": ownerAEmail, "password": passA})
	if res.Status != 403 {
		t.Fatalf("unverified signin status = %d, want 403", res.Status)
	}
	verifyMsg, ok := mailer.latest("verify-email", ownerAEmail)
	if !ok {
		t.Fatal("verification email not sent for Owner A")
	}
	verifyToken := extractToken(t, verifyMsg.ActionURL)
	res = doReq("POST", "/api/auth/verify-email", "", Object{"token": verifyToken})
	if res.Status != 200 {
		t.Fatalf("verify email status = %d", res.Status)
	}
	// Single-use verification token must fail on reuse
	res = doReq("POST", "/api/auth/verify-email", "", Object{"token": verifyToken})
	if res.Status != 400 {
		t.Fatalf("reused verification token status = %d, want 400", res.Status)
	}
	res = doReq("POST", "/api/auth/sign-in/email", "", Object{"email": ownerAEmail, "password": passA})
	if res.Status != 200 {
		t.Fatalf("verified signin A status = %d", res.Status)
	}
	cookieA := cookieFrom(res)

	// 2. Password reset revokes prior session and token is single-use
	res = doReq("POST", "/api/auth/request-password-reset", "", Object{"email": ownerAEmail})
	if res.Status != 200 {
		t.Fatalf("request reset status = %d", res.Status)
	}
	resetMsg, ok := mailer.latest("reset-password", ownerAEmail)
	if !ok {
		t.Fatal("reset email not sent for Owner A")
	}
	resetToken := extractToken(t, resetMsg.ActionURL)
	newPassA := "owner-a-new-pass-456"
	res = doReq("POST", "/api/auth/reset-password", "", Object{"token": resetToken, "newPassword": newPassA})
	if res.Status != 200 {
		t.Fatalf("reset password status = %d", res.Status)
	}
	// Prior session cookieA must now be revoked
	res = doReq("GET", "/api/events", cookieA, nil)
	if res.Status != 401 {
		t.Fatalf("old session after password reset status = %d, want 401", res.Status)
	}
	// Reuse of reset token must fail
	res = doReq("POST", "/api/auth/reset-password", "", Object{"token": resetToken, "newPassword": "another-pass-789"})
	if res.Status != 400 {
		t.Fatalf("reused reset token status = %d, want 400", res.Status)
	}
	res = doReq("POST", "/api/auth/sign-in/email", "", Object{"email": ownerAEmail, "password": newPassA})
	if res.Status != 200 {
		t.Fatalf("signin with new password status = %d", res.Status)
	}
	cookieA = cookieFrom(res)

	// 3. Signup & verify Owner B
	res = doReq("POST", "/api/auth/sign-up/email", "", Object{"email": ownerBEmail, "password": passB, "name": "Owner B"})
	if res.Status != 201 {
		t.Fatalf("signup B status = %d", res.Status)
	}
	verifyMsgB, ok := mailer.latest("verify-email", ownerBEmail)
	if !ok {
		t.Fatal("verification email not sent for Owner B")
	}
	res = doReq("POST", "/api/auth/verify-email", "", Object{"token": extractToken(t, verifyMsgB.ActionURL)})
	if res.Status != 200 {
		t.Fatalf("verify B status = %d", res.Status)
	}
	res = doReq("POST", "/api/auth/sign-in/email", "", Object{"email": ownerBEmail, "password": passB})
	if res.Status != 200 {
		t.Fatalf("signin B status = %d", res.Status)
	}
	cookieB := cookieFrom(res)

	// 4. Owner A creates a DRAFT album -> guests cannot see/unlock draft -> publish -> guests can unlock
	slugA := "owner-a-album-" + ID()[:8]
	res = doReq("POST", "/api/events", cookieA, Object{
		"name":     "Owner A Wedding",
		"slug":     slugA,
		"password": "secret-gallery-pass",
		"status":   "DRAFT",
	})
	if res.Status != 201 {
		t.Fatalf("create draft album status = %d", res.Status)
	}
	var eventA Object
	_ = json.Unmarshal([]byte(res.Body), &eventA)
	eventAID := eventA["id"].(string)
	t.Cleanup(func() { _, _ = app.DB.Exec(ctx, "DELETE FROM event WHERE id=$1", eventAID) })

	if r := doReq("GET", "/api/gallery/"+slugA+"/info", "", nil); r.Status != 404 {
		t.Fatalf("draft gallery info status = %d, want 404", r.Status)
	}
	if r := doReq("POST", "/api/gallery/"+slugA+"/unlock", "", Object{"password": "secret-gallery-pass"}); r.Status != 404 {
		t.Fatalf("draft gallery unlock status = %d, want 404", r.Status)
	}

	// Publish & update share slug/name via PATCH /api/events/{id}
	slugAUpdated := slugA + "-live"
	res = doReq("PATCH", "/api/events/"+eventAID, cookieA, Object{
		"slug":   slugAUpdated,
		"status": "READY",
	})
	if res.Status != 200 {
		t.Fatalf("publish draft status = %d body = %s", res.Status, res.Body)
	}
	if r := doReq("POST", "/api/gallery/"+slugAUpdated+"/unlock", "", Object{"password": "secret-gallery-pass"}); r.Status != 200 {
		t.Fatalf("published gallery unlock status = %d, want 200", r.Status)
	}

	// QR endpoint returns valid PNG for Owner A
	res = doReq("GET", "/api/events/"+eventAID+"/qr", cookieA, nil)
	if res.Status != 200 || res.Header.Get("Content-Type") != "image/png" || !strings.HasPrefix(res.Body, "\x89PNG") {
		t.Fatalf("owner A QR status = %d content-type = %q", res.Status, res.Header.Get("Content-Type"))
	}

	// 5. Cross-tenant isolation: Owner B must not see or mutate Owner A's album or access admin backfill
	res = doReq("GET", "/api/events", cookieB, nil)
	if res.Status != 200 {
		t.Fatalf("owner B list status = %d", res.Status)
	}
	var listB []Object
	_ = json.Unmarshal([]byte(res.Body), &listB)
	if len(listB) != 0 {
		t.Fatalf("owner B saw %d events from another tenant", len(listB))
	}

	crossTenantCalls := []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/events/" + eventAID, nil},
		{"PATCH", "/api/events/" + eventAID, Object{"name": "Hijacked"}},
		{"PATCH", "/api/events/" + eventAID + "/password", Object{"password": "hijacked"}},
		{"GET", "/api/events/" + eventAID + "/qr", nil},
		{"DELETE", "/api/events/" + eventAID, nil},
		{"GET", "/api/upload/events/" + eventAID + "/photos/status", nil},
		{"GET", "/api/events/" + eventAID + "/photos/nonexistent/download", nil},
		{"PATCH", "/api/events/" + eventAID + "/photos", Object{"photoIds": []string{"p1"}, "photographerName": "x"}},
		{"DELETE", "/api/events/" + eventAID + "/photos", Object{"photoIds": []string{"p1"}}},
		{"POST", "/api/events/" + eventAID + "/photos/retry", nil},
		{"GET", "/api/events/" + eventAID + "/download/status", nil},
		{"POST", "/api/events/" + eventAID + "/download/build-now", nil},
		{"POST", "/api/events/" + eventAID + "/download/rebuild-all", nil},
		{"POST", "/api/events/" + eventAID + "/download/cancel", nil},
	}
	for _, tc := range crossTenantCalls {
		r := doReq(tc.method, tc.path, cookieB, tc.body)
		if r.Status != 403 {
			t.Fatalf("cross-tenant %s %s status = %d, want 403", tc.method, tc.path, r.Status)
		}
	}

	// Non-admin owners must be denied SuperAdmin backfill endpoint, while seeded ADMIN succeeds
	if r := doReq("GET", "/api/admin/backfill/status", cookieA, nil); r.Status != 403 {
		t.Fatalf("owner backfill status = %d, want 403", r.Status)
	}
	res = doReq("POST", "/api/auth/sign-in/email", "", Object{"email": app.AdminEmail, "password": app.AdminPassword})
	if res.Status != 200 {
		t.Fatalf("superadmin signin status = %d", res.Status)
	}
	adminCookie := cookieFrom(res)
	if r := doReq("GET", "/api/admin/backfill/status", adminCookie, nil); r.Status != 200 {
		t.Fatalf("superadmin backfill status = %d, want 200", r.Status)
	}
}
