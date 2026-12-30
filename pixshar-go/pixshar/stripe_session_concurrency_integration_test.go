package pixshar

import (
	"net/http"
	"os"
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

func TestReviewedConcurrentCheckoutCreatesOneProviderSession(t *testing.T) {
	if os.Getenv("PIXSHAR_STRIPE_MOCK_TEST") != "1" {
		t.Skip("requires official stripe-mock on the disposable project endpoint")
	}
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
	client := stripeCheckoutClient{endpoint: "http://pixshar-checkout.localhost:31211", key: "sk_test_pixsharfixture", http: &http.Client{Transport: transport}}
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
