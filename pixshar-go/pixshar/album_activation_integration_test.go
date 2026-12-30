package pixshar

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func pendingPurchaseFixture(t *testing.T) (*App, context.Context, string, string, string, string) {
	t.Helper()
	app, ctx, event, admin, other := purchaseFixture(t)
	if _, err := app.DB.Exec(ctx, `UPDATE "user" SET "emailVerified"=true,native_role=CASE WHEN id=$1 THEN 'ADMIN' ELSE 'OWNER' END WHERE id=ANY($2)`, admin, []string{admin, other}); err != nil {
		t.Fatal(err)
	}
	var purchase string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		purchase, err = createAlbumPurchase(ctx, tx, event, admin, "5gb-90d", 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return app, ctx, event, purchase, admin, other
}

func TestApprovedVerifiedActivationStartsFixedTermAndSchedulesReminders(t *testing.T) {
	app, ctx, event, purchase, admin, other := pendingPurchaseFixture(t)
	activate := func(verifier, reference string) (time.Time, error) {
		var activated time.Time
		err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			var err error
			activated, err = attestAlbumPayment(ctx, tx, purchase, verifier, reference)
			return err
		})
		return activated, err
	}
	if _, err := activate(other, "invoice-2026-001"); !errors.Is(err, errActivationForbidden) {
		t.Fatalf("owner attestation = %v, want administrator required", err)
	}
	if _, err := activate(admin, "x"); !errors.Is(err, errInvalidPaymentRef) {
		t.Fatalf("invalid payment reference = %v", err)
	}
	activated, err := activate(admin, "invoice-2026-001")
	if err != nil {
		t.Fatal(err)
	}
	var paid, expiry time.Time
	if err := app.DB.QueryRow(ctx, `SELECT paid_at,expires_at FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&paid, &expiry); err != nil {
		t.Fatal(err)
	}
	if !paid.Equal(activated) || expiry.Sub(paid) != 90*24*time.Hour {
		t.Fatalf("paid at %v, expiry %v; want a 90-day term from %v", paid, expiry, activated)
	}
	retried, err := activate(admin, "invoice-2026-001")
	if err != nil || !retried.Equal(activated) {
		t.Fatalf("repeated attestation = %v, %v; want %v", retried, err, activated)
	}
	if _, err := activate(admin, "invoice-2026-002"); !errors.Is(err, errActivationConflict) {
		t.Fatalf("second payment reference = %v, want activation conflict", err)
	}
	rows, err := app.DB.Query(ctx, `SELECT days_before,due_at FROM pixshar_album_reminder WHERE purchase_id=$1 ORDER BY days_before DESC`, purchase)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []int{30, 7, 1}
	index := 0
	for rows.Next() {
		var days int
		var due time.Time
		if err := rows.Scan(&days, &due); err != nil {
			t.Fatal(err)
		}
		if index >= len(want) || days != want[index] || expiry.Sub(due) != time.Duration(days)*24*time.Hour {
			t.Fatalf("reminder %d due %v for expiry %v", days, due, expiry)
		}
		index++
	}
	if err := rows.Err(); err != nil || index != len(want) {
		t.Fatalf("reminder count = %d, error = %v; want 3", index, err)
	}
	secondApp, secondCtx, _, secondPurchase, secondAdmin, _ := pendingPurchaseFixture(t)
	err = pgx.BeginFunc(secondCtx, secondApp.DB, func(tx pgx.Tx) error {
		_, err := attestAlbumPayment(secondCtx, tx, secondPurchase, secondAdmin, "invoice-2026-001")
		return err
	})
	if !errors.Is(err, errPaymentReference) {
		t.Fatalf("reused payment reference on another album = %v, want conflict", err)
	}
}
