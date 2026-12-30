package pixshar

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestApprovedCheckoutPaymentSnapshotsPurchase(t *testing.T) {
	app, ctx, event, owner, _ := purchaseFixture(t)
	var purchase, payment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		purchase, err = createAlbumPurchase(ctx, tx, event, owner, "5gb-90d", 1)
		if err != nil {
			return err
		}
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive; rate pending seller confirmation")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	var status, currency, basis string
	var cents int
	var ordered bool
	if err := app.DB.QueryRow(ctx, `SELECT status,currency,gross_cents,tax_basis,ordered_at IS NOT NULL
		FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &currency, &cents, &basis, &ordered); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || currency != "EUR" || cents != 2400 || basis != "Germany; VAT-inclusive; rate pending seller confirmation" || !ordered {
		t.Fatalf("payment = %q %q %d %q ordered=%v", status, currency, cents, basis, ordered)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='invented' WHERE id=$1`, payment); err == nil {
		t.Fatal("payment accepted an unsupported status")
	}
	err = pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		_, err := createCheckoutPayment(ctx, tx, "missing-purchase", "Germany; VAT-inclusive")
		return err
	})
	if !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("missing purchase = %v, want no rows", err)
	}
}
