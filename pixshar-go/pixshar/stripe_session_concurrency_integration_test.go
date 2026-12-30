package pixshar

import (
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
)

type checkoutCountingTransport struct{ requests atomic.Int32 }

func (c *checkoutCountingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	c.requests.Add(1)
	return http.DefaultTransport.RoundTrip(req)
}

func TestReviewedCheckoutRechecksAdverseHoldAfterSelection(t *testing.T) {
	endpoint := stripeMockEndpoint(t)
	app, ctx, _, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	transport := &checkoutCountingTransport{}
	client := stripeCheckoutClient{endpoint: endpoint, key: "sk_test_pixsharfixture", http: &http.Client{Transport: transport}}
	checkout := func() (stripeCheckoutSession, error) {
		return app.createCheckoutSession(ctx, client, payment, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel")
	}
	for _, reason := range []string{"refunded", "disputed"} {
		if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=$2 WHERE id=$1`, purchase, reason); err != nil {
			t.Fatal(err)
		}
		if _, err := checkout(); !errors.Is(err, errCheckoutUnavailable) {
			t.Fatalf("%s hold after selection: error=%v", reason, err)
		}
	}
	if got := transport.requests.Load(); got != 0 {
		t.Fatalf("held checkout sent %d provider requests", got)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason='failed' WHERE id=$1`, purchase); err != nil {
		t.Fatal(err)
	}
	if session, err := checkout(); err != nil || session.URL == "" {
		t.Fatalf("failed-payment retry: session=%#v error=%v", session, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason='refunded' WHERE id=$1`, purchase); err != nil {
		t.Fatal(err)
	}
	if _, err := checkout(); !errors.Is(err, errCheckoutUnavailable) {
		t.Fatalf("cached checkout after hold: error=%v", err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=NULL WHERE id=$1`, purchase); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET review_required=true WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	if _, err := checkout(); !errors.Is(err, errCheckoutUnavailable) {
		t.Fatalf("cached checkout after review: error=%v", err)
	}
	if got := transport.requests.Load(); got != 1 {
		t.Fatalf("provider requests=%d, want one", got)
	}
}

func TestReviewedConcurrentCheckoutCreatesOneProviderSession(t *testing.T) {
	endpoint := stripeMockEndpoint(t)
	app, ctx, _, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	transport := &checkoutCountingTransport{}
	client := stripeCheckoutClient{endpoint: endpoint, key: "sk_test_pixsharfixture", http: &http.Client{Transport: transport}}
	start := make(chan struct{})
	sessions := make([]stripeCheckoutSession, 4)
	errs := make([]error, len(sessions))
	var wg sync.WaitGroup
	for i := range sessions {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			sessions[i], errs[i] = app.createCheckoutSession(ctx, client, payment, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel")
		}(i)
	}
	close(start)
	wg.Wait()
	for i := range sessions {
		if errs[i] != nil || sessions[i].ID == "" || sessions[i] != sessions[0] {
			t.Fatalf("concurrent sessions = %v, errors = %v", sessions, errs)
		}
	}
	if got := transport.requests.Load(); got != 1 {
		t.Fatalf("Stripe requests = %d, want one", got)
	}
}
