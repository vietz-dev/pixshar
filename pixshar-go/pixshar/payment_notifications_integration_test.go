package pixshar

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestApprovedPaymentNotificationRetriesDelivery(t *testing.T) {
	app, ctx, event, purchase, owner, _ := pendingPurchaseFixture(t)
	var payment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive; rate pending seller confirmation")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='paid' WHERE id=$1`, payment); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'paid')`, payment)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	blocked := filepath.Join(dir, "blocked")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Mail = outboxMailer{dir: blocked}
	if err := app.sendPaymentNotification(ctx); err == nil {
		t.Fatal("delivery unexpectedly succeeded with an unavailable outbox")
	}
	var attempts int
	var sent, retry bool
	if err := app.DB.QueryRow(ctx, `SELECT attempts,sent_at IS NOT NULL,next_attempt_at>now() FROM pixshar_payment_notification WHERE payment_id=$1`, payment).Scan(&attempts, &sent, &retry); err != nil || attempts != 1 || sent || !retry {
		t.Fatalf("after failure: attempts=%d sent=%v retry=%v error=%v", attempts, sent, retry, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_payment_notification SET next_attempt_at=now()-interval '1 minute' WHERE payment_id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(dir, "outbox")
	app.Mail = outboxMailer{dir: output}
	if err := app.sendPaymentNotification(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(output)
	if err != nil || len(entries) != 1 {
		t.Fatalf("delivered messages = %d, error = %v", len(entries), err)
	}
	data, err := os.ReadFile(filepath.Join(output, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var message MailMessage
	if err := json.Unmarshal(data, &message); err != nil {
		t.Fatal(err)
	}
	var email string
	if err := app.DB.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, owner).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if message.To != email || message.Kind != "payment-paid" || message.ActionURL != app.Origin+"/admin/events/"+event {
		t.Fatalf("incorrect payment notification: %#v", message)
	}
	if err := app.DB.QueryRow(ctx, `SELECT attempts,sent_at IS NOT NULL FROM pixshar_payment_notification WHERE payment_id=$1`, payment).Scan(&attempts, &sent); err != nil || attempts != 2 || !sent {
		t.Fatalf("after retry: attempts=%d sent=%v error=%v", attempts, sent, err)
	}
}
