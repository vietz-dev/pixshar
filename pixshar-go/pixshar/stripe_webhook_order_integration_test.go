package pixshar

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	stripe "github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

func signedPaidOrderFixture(t *testing.T, payment, sessionID, eventID, intent string) *webhook.SignedPayload {
	t.Helper()
	payload, err := json.Marshal(map[string]interface{}{
		"id": eventID, "object": "event", "api_version": stripe.APIVersion, "type": "checkout.session.completed",
		"livemode": false, "data": map[string]interface{}{"object": map[string]interface{}{
			"id": sessionID, "object": "checkout.session", "livemode": false, "mode": "payment", "status": "complete",
			"payment_status": "paid", "payment_intent": intent, "currency": "eur", "amount_total": 2400,
			"client_reference_id": payment, "metadata": map[string]string{"payment_id": payment},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: "whsec_local_fixture_only"})
}

func TestApprovedPaidWebhookRecoversUnrecordedSession(t *testing.T) {
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	signed := signedPaidOrderFixture(t, payment, "cs_test_recovered", "evt_test_recovered", "pi_test_recovered")
	for range 2 {
		if err := app.acceptStripePaidWebhook(ctx, signed.Payload, signed.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var session string
	var captures, activations int
	if err := app.DB.QueryRow(ctx, `SELECT provider_session_id,
		(SELECT count(*) FROM pixshar_stripe_capture WHERE payment_id=$1),
		(SELECT count(*) FROM pixshar_album_activation WHERE purchase_id=$2)
		FROM pixshar_checkout_payment WHERE id=$1`, payment, purchase).Scan(&session, &captures, &activations); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || !active || session != "cs_test_recovered" || captures != 1 || activations != 1 {
		t.Fatalf("recovered session=%q active=%v captures=%d activations=%d error=%v", session, active, captures, activations, err)
	}
}

func TestReviewedPaidWebhookAfterAlbumDeletionIsRecorded(t *testing.T) {
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_deleted' WHERE id=$1`, payment)
		return err
	}); err != nil {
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
	signed := signedPaidOrderFixture(t, payment, "cs_test_deleted", "evt_test_deleted", "pi_test_deleted")
	for range 2 {
		if err := app.acceptStripePaidWebhook(ctx, signed.Payload, signed.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, reason string
	var review bool
	var captures, activations, notifications int
	if err := app.DB.QueryRow(ctx, `SELECT status,review_required,review_reason,
		(SELECT count(*) FROM pixshar_stripe_capture WHERE payment_id=$1),
		(SELECT count(*) FROM pixshar_album_activation WHERE purchase_id=$2),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=$1)
		FROM pixshar_checkout_payment WHERE id=$1`, payment, purchase).Scan(&status, &review, &reason, &captures, &activations, &notifications); err != nil {
		t.Fatal(err)
	}
	if status != "paid" || !review || reason != "album_deleted" || captures != 1 || activations != 0 || notifications != 1 {
		t.Fatalf("deleted album: status=%q review=%v reason=%q captures=%d activations=%d notifications=%d", status, review, reason, captures, activations, notifications)
	}
}

func TestReviewedDuplicateCaptureIsRecordedWithoutRestartingAlbum(t *testing.T) {
	app, ctx, _, purchase, admin, _ := pendingPurchaseFixture(t)
	var payment string
	var activated time.Time
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_duplicate' WHERE id=$1`, payment); err != nil {
			return err
		}
		activated, err = attestAlbumPayment(ctx, tx, purchase, admin, "invoice-2026-duplicate")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	signed := signedPaidOrderFixture(t, payment, "cs_test_duplicate", "evt_test_duplicate", "pi_test_duplicate")
	if err := app.acceptStripePaidWebhook(ctx, signed.Payload, signed.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var paid time.Time
	var status, reason string
	var review bool
	var captures, activations int
	if err := app.DB.QueryRow(ctx, `SELECT a.paid_at,p.status,p.review_required,p.review_reason,
		(SELECT count(*) FROM pixshar_stripe_capture WHERE payment_id=$1),
		(SELECT count(*) FROM pixshar_album_activation WHERE purchase_id=$2)
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment, purchase).
		Scan(&paid, &status, &review, &reason, &captures, &activations); err != nil {
		t.Fatal(err)
	}
	if !paid.Equal(activated) || status != "paid" || !review || reason != "duplicate_capture" || captures != 1 || activations != 1 {
		t.Fatalf("duplicate capture: paid=%v status=%q review=%v reason=%q captures=%d activations=%d", paid, status, review, reason, captures, activations)
	}
}

func TestReviewedLatePaidWebhookKeepsAdverseState(t *testing.T) {
	for _, prior := range []string{"refunded", "disputed", "failed", "cancelled"} {
		t.Run(prior, func(t *testing.T) {
			app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
			var payment string
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
				var err error
				payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
				if err != nil {
					return err
				}
				_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status=$2,provider_session_id='cs_test_late' WHERE id=$1`, payment, prior)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			signed := signedPaidOrderFixture(t, payment, "cs_test_late", "evt_test_late_"+prior, "pi_test_late_"+prior)
			if err := app.acceptStripePaidWebhook(ctx, signed.Payload, signed.Header, "whsec_local_fixture_only", true); err != nil {
				t.Fatal(err)
			}
			var status, reason string
			var review bool
			var captures int
			if err := app.DB.QueryRow(ctx, `SELECT status,review_required,review_reason,(SELECT count(*) FROM pixshar_stripe_capture WHERE payment_id=$1)
				FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &review, &reason, &captures); err != nil {
				t.Fatal(err)
			}
			wantStatus, wantReason := "paid", "out_of_order_paid"
			if prior == "refunded" || prior == "disputed" {
				wantStatus, wantReason = prior, "paid_after_adverse"
			}
			active, _, err := albumAccess(ctx, app.DB, event)
			if err != nil || active || status != wantStatus || !review || reason != wantReason || captures != 1 {
				t.Fatalf("prior=%s status=%s reason=%s review=%v active=%v captures=%d error=%v", prior, status, reason, review, active, captures, err)
			}
		})
	}
}
