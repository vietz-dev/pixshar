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

func TestApprovedPaymentStateNotificationsDeliver(t *testing.T) {
	for _, fixture := range []struct {
		kind  string
		intro string
	}{
		{"failed", "Deine Zahlung konnte nicht abgeschlossen werden."},
		{"cancelled", "Dein Zahlungsvorgang wurde abgebrochen oder ist abgelaufen."},
		{"refunded", "Deine Zahlung wurde erstattet."},
		{"disputed", "Deine Zahlung wurde angefochten."},
	} {
		t.Run(fixture.kind, func(t *testing.T) {
			app, ctx, event, purchase, owner, _ := pendingPurchaseFixture(t)
			var payment string
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
				var err error
				payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
				if err != nil {
					return err
				}
				if fixture.kind == "refunded" || fixture.kind == "disputed" {
					if _, err := activateLockedAlbumPayment(ctx, tx, purchase, event, "stripe", "pi_test_notice", nil); err != nil {
						return err
					}
					if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_payment_id='pi_test_notice' WHERE id=$1`, payment); err != nil {
						return err
					}
				}
				if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status=$2 WHERE id=$1`, payment, fixture.kind); err != nil {
					return err
				}
				_, err = tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,$2)`, payment, fixture.kind)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			output := t.TempDir()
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
			if message.To != email || message.Kind != "payment-"+fixture.kind || message.ActionURL != app.Origin+"/admin/events/"+event ||
				!strings.Contains(message.Text, fixture.intro) || !strings.Contains(message.Text, "24,00 EUR") || !strings.Contains(message.Text, "5 GB") {
				t.Fatalf("incorrect %s notification: %#v", fixture.kind, message)
			}
			var attempts int
			var sent bool
			if err := app.DB.QueryRow(ctx, `SELECT attempts,sent_at IS NOT NULL FROM pixshar_payment_notification WHERE payment_id=$1 AND kind=$2`, payment, fixture.kind).
				Scan(&attempts, &sent); err != nil || attempts != 1 || !sent {
				t.Fatalf("notification attempts=%d sent=%v error=%v", attempts, sent, err)
			}
		})
	}
}

func TestApprovedPaymentNotificationsSkipSupersededState(t *testing.T) {
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		if _, err := activateLockedAlbumPayment(ctx, tx, purchase, event, "stripe", "pi_test_superseded", nil); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='paid',provider_payment_id='pi_test_superseded' WHERE id=$1`, payment); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'cancelled')`, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	output := t.TempDir()
	app.Mail = outboxMailer{dir: output}
	if err := app.sendPaymentNotification(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("superseded notification error = %v, want no work", err)
	}
	entries, err := os.ReadDir(output)
	if err != nil || len(entries) != 0 {
		t.Fatalf("superseded notification sent %d messages, error = %v", len(entries), err)
	}
}
