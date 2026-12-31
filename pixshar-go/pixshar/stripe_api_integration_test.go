package pixshar

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	stripe "github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

func TestApprovedCheckoutRoutesAreOwnerScopedAndActivationIsHeld(t *testing.T) {
	endpoint := stripeMockEndpoint(t)
	a, ctx, event, purchase, owner, other := pendingPurchaseFixture(t)
	a.HostedMode, a.PaidAlbumsEnabled = true, true
	a.Origin = "http://pixshar-checkout.localhost"
	a.stripeTaxBasis = "Germany; VAT-inclusive; rate pending seller confirmation"
	a.stripeWebhookSecret = "whsec_local_fixture_only"
	a.stripeCheckout = stripeCheckoutClient{endpoint: endpoint, key: "sk_test_pixsharfixture", http: http.DefaultClient}
	if _, err := a.DB.Exec(ctx, `UPDATE "user" SET "emailVerified"=true WHERE id=ANY($1)`, []string{owner, other}); err != nil {
		t.Fatal(err)
	}
	tokens := map[string]string{owner: ID(), other: ID()}
	for user, token := range tokens {
		if _, err := a.DB.Exec(ctx, `INSERT INTO session(id,"userId",token,"expiresAt","updatedAt") VALUES($1,$2,$3,now()+interval '1 day',now())`, ID(), user, token); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if _, err := a.DB.Exec(ctx, `DELETE FROM session WHERE "userId"=ANY($1)`, []string{owner, other}); err != nil {
			t.Error(err)
		}
	})
	env := config.ReadEnv(".").With(map[string]string{"APP_ENV": "testing", "DATABASE_URL": ""})
	application, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return a }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Post("/events/{id}/checkout", Owner(StartStripeCheckout))
		r.Get("/events/{id}/payment", Owner(AlbumPaymentState))
		r.Post("/stripe/webhook", StripeWebhook)
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	server := httptest.NewServer(application)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	base := "http://pixshar-checkout.localhost:" + port
	post := func(path, user string, body []byte, signature string) (int, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodPost, base+path, bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		if token := tokens[user]; token != "" {
			req.AddCookie(&http.Cookie{Name: a.identityName("session_token"), Value: token + "." + a.mac(token, base64.StdEncoding)})
		}
		if signature != "" {
			req.Header.Set("Stripe-Signature", signature)
		}
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		payload, err := io.ReadAll(response.Body)
		if err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, payload
	}
	path := "/api/events/" + event + "/checkout"
	if status, _ := post(path, owner, nil, ""); status != http.StatusNotFound {
		t.Fatalf("default checkout status = %d, want 404", status)
	}
	a.StripeTestCheckoutEnabled = true
	if status, _ := post(path, other, nil, ""); status != http.StatusForbidden {
		t.Fatalf("other owner checkout status = %d, want 403", status)
	}
	status, body := post(path, owner, nil, "")
	if status != http.StatusOK {
		t.Fatalf("checkout status = %d: %s", status, body)
	}
	var response struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &response); err != nil || response.URL == "" {
		t.Fatalf("checkout response = %s, error = %v", body, err)
	}
	status, retried := post(path, owner, nil, "")
	if status != http.StatusOK || string(retried) != string(body) {
		t.Fatalf("retry status = %d, body = %s; want same checkout", status, retried)
	}
	var payment, session string
	var count int
	if err := a.DB.QueryRow(ctx, `SELECT min(id),min(provider_session_id),count(*) FROM pixshar_checkout_payment WHERE purchase_id=$1`, purchase).Scan(&payment, &session, &count); err != nil || count != 1 {
		t.Fatalf("payment count = %d, error = %v", count, err)
	}
	getPayment := func(user string) (int, map[string]interface{}) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+"/api/events/"+event+"/payment", nil)
		if err != nil {
			t.Fatal(err)
		}
		token := tokens[user]
		req.AddCookie(&http.Cookie{Name: a.identityName("session_token"), Value: token + "." + a.mac(token, base64.StdEncoding)})
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		var state map[string]interface{}
		if err := json.NewDecoder(response.Body).Decode(&state); err != nil {
			t.Fatal(err)
		}
		return response.StatusCode, state
	}
	if status, _ := getPayment(other); status != http.StatusForbidden {
		t.Fatalf("other owner payment status = %d, want 403", status)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET created_at=clock_timestamp()-interval '23 hours 30 minutes' WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	if status, state := getPayment(owner); status != http.StatusOK || state["checkoutAvailable"] != false {
		t.Fatalf("old session state = %v, status = %d", state, status)
	}
	if status, _ := post(path, owner, nil, ""); status != http.StatusConflict {
		t.Fatalf("old session checkout status = %d, want 409", status)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id=NULL,checkout_url=NULL WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	if status, state := getPayment(owner); status != http.StatusOK || state["checkoutAvailable"] != true {
		t.Fatalf("old sessionless state = %v, status = %d", state, status)
	}
	if status, response := post(path, owner, nil, ""); status != http.StatusOK {
		t.Fatalf("old sessionless checkout status = %d: %s", status, response)
	}
	var oldStatus string
	if err := a.DB.QueryRow(ctx, `SELECT status FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&oldStatus); err != nil || oldStatus != "cancelled" {
		t.Fatalf("old sessionless payment status = %q, error = %v", oldStatus, err)
	}
	if err := a.DB.QueryRow(ctx, `SELECT id,provider_session_id FROM pixshar_checkout_payment WHERE purchase_id=$1 AND status='pending'`, purchase).Scan(&payment, &session); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct{ status, hold string }{
		{"refunded", ""}, {"disputed", ""}, {"pending", "refunded"}, {"pending", "disputed"},
	} {
		if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET status=$2 WHERE id=$1`, payment, test.status); err != nil {
			t.Fatal(err)
		}
		if _, err := a.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=NULLIF($2,'') WHERE id=$1`, purchase, test.hold); err != nil {
			t.Fatal(err)
		}
		if status, state := getPayment(owner); status != http.StatusOK || state["checkoutAvailable"] != false {
			t.Fatalf("adverse status=%s hold=%s: payment state=%v http=%d", test.status, test.hold, state, status)
		}
		if status, _ := post(path, owner, nil, ""); status != http.StatusConflict {
			t.Fatalf("adverse status=%s hold=%s: checkout http=%d, want 409", test.status, test.hold, status)
		}
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason='failed' WHERE id=$1`, purchase); err != nil {
		t.Fatal(err)
	}
	for _, state := range []string{"pending", "failed", "cancelled"} {
		if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET status=$2 WHERE id=$1`, payment, state); err != nil {
			t.Fatal(err)
		}
		status, body := getPayment(owner)
		if status != http.StatusOK || body["status"] != state || body["checkoutAvailable"] != true || body["reviewRequired"] != false {
			t.Fatalf("payment state = %v, status = %d; want %s and available test checkout", body, status, state)
		}
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='failed' WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	failedPayment := payment
	if status, response := post(path, owner, nil, ""); status != http.StatusOK {
		t.Fatalf("failed-payment retry status = %d: %s", status, response)
	}
	if err := a.DB.QueryRow(ctx, `SELECT id,provider_session_id FROM pixshar_checkout_payment WHERE purchase_id=$1 AND status='pending'`, purchase).Scan(&payment, &session); err != nil || payment == failedPayment {
		t.Fatalf("failed-payment retry id=%q old=%q error=%v", payment, failedPayment, err)
	}
	var failedStatus string
	if err := a.DB.QueryRow(ctx, `SELECT status FROM pixshar_checkout_payment WHERE id=$1`, failedPayment).Scan(&failedStatus); err != nil || failedStatus != "failed" {
		t.Fatalf("previous payment status=%q error=%v", failedStatus, err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=NULL WHERE id=$1`, purchase); err != nil {
		t.Fatal(err)
	}
	// A refunded earlier capture can leave an unactivated album without an adverse hold.
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='refunded',provider_payment_id='pi_test_earlier_capture' WHERE id=$1`, failedPayment); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `INSERT INTO pixshar_stripe_capture(reference,payment_id,gross_cents,currency,refunded_cents)
		VALUES('pi_test_earlier_capture',$1,2400,'EUR',2400)`, failedPayment); err != nil {
		t.Fatal(err)
	}
	if status, state := getPayment(owner); status != http.StatusOK || state["checkoutAvailable"] != false {
		t.Errorf("payment state after earlier capture = %v, http = %d; want checkout unavailable", state, status)
	}
	if status, _ := post(path, owner, nil, ""); status != http.StatusConflict {
		t.Errorf("checkout after earlier capture = %d, want 409", status)
	}
	if cached, err := a.createCheckoutSession(ctx, a.stripeCheckout, payment, "", ""); !errors.Is(err, errCheckoutUnavailable) || cached.URL != "" {
		t.Errorf("session issuance after earlier capture = %#v, %v; want no URL", cached, err)
	}
	if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_stripe_capture WHERE payment_id=$1`, failedPayment); err != nil {
		t.Fatal(err)
	}
	payload := []byte(fmt.Sprintf(`{"id":"evt_test_route","object":"event","api_version":%q,"type":"checkout.session.completed","livemode":false,"data":{"object":{"id":%q,"object":"checkout.session","livemode":false,"mode":"payment","status":"complete","payment_status":"paid","payment_intent":"pi_test_route","currency":"eur","amount_total":2400,"client_reference_id":%q,"metadata":{"payment_id":%q}}}}`, stripe.APIVersion, session, payment, payment))
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: a.stripeWebhookSecret})
	if status, _ := post("/api/stripe/webhook", "", signed.Payload, signed.Header); status != http.StatusServiceUnavailable {
		t.Fatalf("held activation status = %d, want 503", status)
	}
	active, _, err := albumAccess(ctx, a.DB, event)
	if err != nil || active {
		t.Fatalf("held webhook activated album: %v, %v", active, err)
	}
	a.stripeActivationReady = true
	if status, _ := post("/api/stripe/webhook", "", signed.Payload, "t=1,v1=invalid"); status != http.StatusBadRequest {
		t.Fatalf("invalid signature status = %d, want 400", status)
	}
	if status, body := post("/api/stripe/webhook", "", signed.Payload, signed.Header); status != http.StatusOK {
		t.Fatalf("verified webhook status = %d: %s", status, body)
	}
	active, _, err = albumAccess(ctx, a.DB, event)
	if err != nil || !active {
		t.Fatalf("verified webhook did not activate album: %v, %v", active, err)
	}
}
