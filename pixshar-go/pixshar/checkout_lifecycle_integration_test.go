package pixshar

import (
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestReviewedCheckoutReusesConcurrentAttemptAndSnapshotsBuyer(t *testing.T) {
	app, ctx, event, purchase, owner, _ := pendingPurchaseFixture(t)
	start := make(chan struct{})
	ids := make([]string, 4)
	errs := make([]error, len(ids))
	var wg sync.WaitGroup
	for i := range ids {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			errs[i] = pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
				var err error
				ids[i], err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
				return err
			})
		}(i)
	}
	close(start)
	wg.Wait()
	for i := range ids {
		if errs[i] != nil || ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("concurrent checkout attempts = %v, errors = %v", ids, errs)
		}
	}
	var count int
	var buyer, email, ownerEmail string
	if err := app.DB.QueryRow(ctx, `SELECT count(*),min(buyer_user_id),min(buyer_email) FROM pixshar_checkout_payment WHERE purchase_id=$1`, purchase).Scan(&count, &buyer, &email); err != nil {
		t.Fatal(err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, owner).Scan(&ownerEmail); err != nil {
		t.Fatal(err)
	}
	if count != 1 || buyer != owner || email != ownerEmail {
		t.Fatalf("attempts=%d buyer=%q email=%q, want one owner snapshot", count, buyer, email)
	}
	if _, err := app.DB.Exec(ctx, `DELETE FROM event WHERE id=$1`, event); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_album_purchase WHERE id=$1`, purchase); err != nil {
			t.Error(err)
		}
	})
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		_, err := createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("checkout after album deletion = %v, want no matching album", err)
	}
	client := stripeCheckoutClient{key: "sk_test_pixsharfixture"}
	if _, err := app.createCheckoutSession(ctx, client, ids[0], "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel"); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("session after album deletion = %v, want no matching album", err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT buyer_user_id,buyer_email FROM pixshar_checkout_payment WHERE id=$1`, ids[0]).Scan(&buyer, &email); err != nil || buyer != owner || email != ownerEmail {
		t.Fatalf("buyer snapshot after deletion = %q %q, error = %v", buyer, email, err)
	}
}
