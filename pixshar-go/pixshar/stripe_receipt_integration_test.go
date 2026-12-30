package pixshar

import (
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

func TestApprovedReceiptIsOwnerScopedAndRequiresVerifiedPayment(t *testing.T) {
	endpoint := stripeMockEndpoint(t)
	a, ctx, event, purchase, owner, other := pendingPurchaseFixture(t)
	a.HostedMode, a.PaidAlbumsEnabled, a.StripeTestCheckoutEnabled = true, true, true
	a.SupportEmail = "support@example.com"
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
	var payment string
	if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_receipt' WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	env := config.ReadEnv(".").With(map[string]string{"APP_ENV": "testing", "DATABASE_URL": ""})
	application, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return a }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Get("/events/{id}/payment", Owner(AlbumPaymentState))
		r.Get("/events/{id}/receipt", Owner(AlbumStripeReceipt))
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
	base := "http://pixshar-checkout.localhost:" + port + "/api/events/" + event
	get := func(path, user string) (*http.Response, map[string]interface{}) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, base+path, nil)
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
		var body map[string]interface{}
		if err := json.NewDecoder(response.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return response, body
	}
	if response, _ := get("/receipt", other); response.StatusCode != http.StatusForbidden {
		t.Fatalf("other owner receipt status=%d", response.StatusCode)
	}
	if response, _ := get("/receipt", owner); response.StatusCode != http.StatusNotFound {
		t.Fatalf("pending receipt status=%d", response.StatusCode)
	}
	if response, body := get("/payment", owner); response.StatusCode != http.StatusOK || body["receiptAvailable"] != false || body["supportEmail"] != "support@example.com" {
		t.Fatalf("pending payment status=%d body=%v", response.StatusCode, body)
	}
	paid := signedPaidOrderFixture(t, payment, "cs_test_receipt", "evt_test_receipt_paid", "pi_test_receipt")
	if err := a.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	if response, body := get("/payment", owner); response.StatusCode != http.StatusOK || body["receiptAvailable"] != true || response.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("paid payment status=%d body=%v cache=%q", response.StatusCode, body, response.Header.Get("Cache-Control"))
	}
	if response, body := get("/receipt", owner); response.StatusCode != http.StatusServiceUnavailable || body["url"] != nil || response.Header.Get("Cache-Control") != "private, no-store" {
		t.Fatalf("incomplete mock receipt status=%d body=%v cache=%q", response.StatusCode, body, response.Header.Get("Cache-Control"))
	}
}
