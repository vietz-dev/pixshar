package pixshar

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestApprovedPaymentNotificationRetriesDelivery(t *testing.T) {
	app, ctx, event, purchase, owner, _ := pendingPurchaseFixture(t)
	var payment, extraPayment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive; rate pending seller confirmation")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='cancelled' WHERE id=$1`, payment); err != nil {
			return err
		}
		extraPayment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive; rate pending seller confirmation")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='paid',provider_payment_id='pi_test_wedding' WHERE id=$1`, payment); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_album_purchase SET paid_at=timestamptz '2040-06-01 12:34:56+00',expires_at=timestamptz '2040-08-30 12:34:56+00' WHERE id=$1`, purchase); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO pixshar_album_activation(purchase_id,method,reference,activated_at)
			SELECT id,'stripe','pi_test_wedding',paid_at FROM pixshar_album_purchase WHERE id=$1`, purchase); err != nil {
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
	message := readPaymentNotification(t, output)
	var email string
	if err := app.DB.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, owner).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if message.To != email || message.Kind != "payment-paid" || message.ActionURL != app.Origin+"/admin/events/"+event {
		t.Fatalf("incorrect payment notification: %#v", message)
	}
	for _, detail := range []string{"24,00 EUR", "5 GB", "Germany; VAT-inclusive; rate pending seller confirmation", "pi_test_wedding", "30.08.2040 12:34 UTC"} {
		if !strings.Contains(message.Text, detail) {
			t.Fatalf("payment confirmation is missing %q", detail)
		}
	}
	if err := app.DB.QueryRow(ctx, `SELECT attempts,sent_at IS NOT NULL FROM pixshar_payment_notification WHERE payment_id=$1`, payment).Scan(&attempts, &sent); err != nil || attempts != 2 || !sent {
		t.Fatalf("after retry: attempts=%d sent=%v error=%v", attempts, sent, err)
	}

	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='paid',provider_payment_id='pi_test_other_capture' WHERE id=$1`, extraPayment); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'paid')`, extraPayment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	otherOutput := filepath.Join(dir, "other-outbox")
	app.Mail = outboxMailer{dir: otherOutput}
	if err := app.sendPaymentNotification(ctx); err != nil {
		t.Fatal(err)
	}
	other := readPaymentNotification(t, otherOutput)
	if other.Kind != "payment-paid" || !strings.Contains(other.Text, "pi_test_other_capture") || strings.Contains(other.Text, "Laufzeit endet:") {
		t.Fatalf("additional capture must be confirmed without inheriting the term: %#v", other)
	}
}

func TestReviewedPaymentNotificationReportsMissingVerifiedRecipient(t *testing.T) {
	app, ctx, _, purchase, owner, _ := pendingPurchaseFixture(t)
	var payment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='paid',provider_payment_id='pi_test_recipient' WHERE id=$1`, payment); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'paid')`, payment); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE "user" SET "emailVerified"=false WHERE id=$1`, owner)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	app.Mail = outboxMailer{dir: t.TempDir()}
	err = app.sendPaymentNotification(ctx)
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("unverified recipient = %v, want an observable delivery failure", err)
	}
	var retry bool
	if err := app.DB.QueryRow(ctx, `SELECT sent_at IS NULL AND next_attempt_at>now() FROM pixshar_payment_notification WHERE payment_id=$1`, payment).Scan(&retry); err != nil || !retry {
		t.Fatalf("missing-recipient retry = %v, error = %v", retry, err)
	}
}

func TestReviewedPaymentNotificationSurvivesAlbumDeletion(t *testing.T) {
	app, ctx, event, purchase, owner, _ := pendingPurchaseFixture(t)
	var payment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='paid',provider_payment_id='pi_test_deleted_album' WHERE id=$1`, payment); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'paid')`, payment)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `DELETE FROM event WHERE id=$1`, event); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_album_purchase WHERE id=$1`, purchase); err != nil {
			t.Error(err)
		}
	})
	dir := t.TempDir()
	app.Mail = outboxMailer{dir: dir}
	if err := app.sendPaymentNotification(ctx); err != nil {
		t.Fatal(err)
	}
	message := readPaymentNotification(t, dir)
	var email string
	if err := app.DB.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, owner).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if message.To != email || message.ActionURL != app.Origin+"/admin" || !strings.Contains(message.Text, "pi_test_deleted_album") || !strings.Contains(message.Text, "Das Album ist nicht mehr verfügbar") || strings.Contains(message.Text, "Support") {
		t.Fatalf("deleted album payment notification = %#v", message)
	}
}

func readPaymentNotification(t *testing.T, dir string) MailMessage {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("delivered messages = %d, error = %v", len(entries), err)
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var message MailMessage
	if err := json.Unmarshal(data, &message); err != nil {
		t.Fatal(err)
	}
	return message
}
