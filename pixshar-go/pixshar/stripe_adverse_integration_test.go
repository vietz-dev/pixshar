package pixshar

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	stripe "github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

func adversePaymentFixture(t *testing.T) (*App, context.Context, string, string, string) {
	t.Helper()
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_adverse' WHERE id=$1`, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return app, ctx, event, purchase, payment
}

func signedAdverseFixture(t *testing.T, eventID, eventType string, object map[string]interface{}) *webhook.SignedPayload {
	t.Helper()
	payload, err := json.Marshal(map[string]interface{}{
		"id": eventID, "object": "event", "api_version": stripe.APIVersion, "type": eventType,
		"livemode": false, "data": map[string]interface{}{"object": object},
	})
	if err != nil {
		t.Fatal(err)
	}
	return webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: "whsec_local_fixture_only"})
}

func refundFixture(t *testing.T, eventID, payment, intent string, refunded int) *webhook.SignedPayload {
	t.Helper()
	return signedAdverseFixture(t, eventID, "charge.refunded", map[string]interface{}{
		"id": "ch_test_wedding", "object": "charge", "livemode": false, "paid": true,
		"payment_intent": intent, "currency": "eur", "amount": 2400, "amount_captured": 2400,
		"amount_refunded": refunded, "refunded": refunded == 2400, "metadata": map[string]string{"payment_id": payment},
	})
}

func TestApprovedFailedPaymentCanRetryWithoutStaleNotice(t *testing.T) {
	app, ctx, event, purchase, payment := adversePaymentFixture(t)
	failed := signedAdverseFixture(t, "evt_test_failed", "checkout.session.async_payment_failed", map[string]interface{}{
		"id": "cs_test_adverse", "object": "checkout.session", "livemode": false, "mode": "payment", "status": "complete",
		"payment_status": "unpaid", "currency": "eur", "amount_total": 2400,
		"client_reference_id": payment, "metadata": map[string]string{"payment_id": payment},
	})
	for range 2 {
		if err := app.acceptStripePaidWebhook(ctx, failed.Payload, failed.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, hold string
	var notices int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,COALESCE(a.payment_hold_reason,''),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='failed')
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &hold, &notices); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || hold != "failed" || notices != 1 {
		t.Fatalf("failed payment: status=%q hold=%q notifications=%d", status, hold, notices)
	}
	var retry string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		retry, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_retry' WHERE id=$1`, retry)
		return err
	}); err != nil || retry == payment {
		t.Fatalf("retry payment=%q error=%v", retry, err)
	}
	paid := signedPaidOrderFixture(t, retry, "cs_test_retry", "evt_test_retry_paid", "pi_test_retry")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var held bool
	if err := app.DB.QueryRow(ctx, `SELECT payment_hold_reason IS NOT NULL FROM pixshar_album_purchase WHERE id=$1`, purchase).Scan(&held); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || !active || held {
		t.Fatalf("verified retry: active=%v held=%v error=%v", active, held, err)
	}
	output := t.TempDir()
	app.Mail = outboxMailer{dir: output}
	if err := app.sendPaymentNotification(ctx); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(output)
	if err != nil || len(entries) != 1 {
		t.Fatalf("retry notifications=%d error=%v", len(entries), err)
	}
	data, err := os.ReadFile(filepath.Join(output, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var message MailMessage
	if err := json.Unmarshal(data, &message); err != nil || message.Kind != "payment-paid" {
		t.Fatalf("retry notification=%#v error=%v", message, err)
	}
	if err := app.sendPaymentNotification(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("superseded failure notification error=%v", err)
	}
}

func TestApprovedExpiredSessionCannotBeReactivatedByLatePayment(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	expired := signedAdverseFixture(t, "evt_test_expired_webhook", "checkout.session.expired", map[string]interface{}{
		"id": "cs_test_adverse", "object": "checkout.session", "livemode": false, "mode": "payment", "status": "expired",
		"payment_status": "unpaid", "currency": "eur", "amount_total": 2400,
		"client_reference_id": payment, "metadata": map[string]string{"payment_id": payment},
	})
	if err := app.acceptStripePaidWebhook(ctx, expired.Payload, expired.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var status string
	var notices int
	if err := app.DB.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=$1 AND kind='cancelled')
		FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &notices); err != nil || status != "cancelled" || notices != 1 {
		t.Fatalf("expired session: status=%q notifications=%d error=%v", status, notices, err)
	}
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_expired_paid", "pi_test_expired")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var reason string
	var review bool
	if err := app.DB.QueryRow(ctx, `SELECT status,review_required,review_reason FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &review, &reason); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || active || status != "paid" || !review || reason != "out_of_order_paid" {
		t.Fatalf("expired then paid: active=%v status=%q review=%v reason=%q error=%v", active, status, review, reason, err)
	}
}

func TestApprovedRefundHoldsUploadsWithoutDeletingMedia(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_paid_before_refund", "pi_test_refund")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	refunded := signedAdverseFixture(t, "evt_test_refund", "charge.refunded", map[string]interface{}{
		"id": "py_test_wedding", "object": "charge", "livemode": false, "paid": true,
		"payment_intent": "pi_test_refund", "currency": "eur", "amount": 2400, "amount_captured": 2400,
		"amount_refunded": 2400, "refunded": true, "metadata": map[string]string{"payment_id": payment},
	})
	for range 2 {
		if err := app.acceptStripePaidWebhook(ctx, refunded.Payload, refunded.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, hold string
	var refundedCents, captures, notices, photos int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,COALESCE(a.payment_hold_reason,''),p.refunded_cents,
		(SELECT count(*) FROM pixshar_stripe_capture WHERE payment_id=p.id AND refunded_cents=2400),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='refunded'),
		(SELECT count(*) FROM photo WHERE id=$2 AND "eventId"=a.event_id)
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment, photo).
		Scan(&status, &hold, &refundedCents, &captures, &notices, &photos); err != nil {
		t.Fatal(err)
	}
	if status != "refunded" || hold != "refunded" || refundedCents != 2400 || captures != 1 || notices != 1 || photos != 1 {
		t.Fatalf("refund: status=%q hold=%q cents=%d captures=%d notices=%d photos=%d", status, hold, refundedCents, captures, notices, photos)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); !errors.Is(err, errPaymentHold) {
		t.Fatalf("refunded upload admission=%v", err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); err != nil {
		t.Fatalf("refunded media access=%v", err)
	}
}

func TestApprovedRefundIsRecordedAfterAlbumDeletion(t *testing.T) {
	app, ctx, event, purchase, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_deleted_paid", "pi_test_deleted_refund")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `DELETE FROM event WHERE id=$1`, event); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_album_activation WHERE purchase_id=$1`, purchase); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_album_purchase WHERE id=$1`, purchase); err != nil {
			t.Error(err)
		}
	})
	refunded := refundFixture(t, "evt_test_deleted_refund", payment, "pi_test_deleted_refund", 2400)
	if err := app.acceptStripePaidWebhook(ctx, refunded.Payload, refunded.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var status, hold, email string
	var album *string
	var notices int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,a.payment_hold_reason,p.buyer_email,a.event_id,
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='refunded')
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &hold, &email, &album, &notices); err != nil {
		t.Fatal(err)
	}
	if status != "refunded" || hold != "refunded" || email == "" || album != nil || notices != 1 {
		t.Fatalf("deleted album refund: status=%q hold=%q email=%q album=%v notifications=%d", status, hold, email, album, notices)
	}
}

func TestApprovedRefundOfDifferentCaptureRequiresReview(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_original_paid", "pi_test_original")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	refunded := refundFixture(t, "evt_test_other_refund", payment, "pi_test_other_capture", 2400)
	if err := app.acceptStripePaidWebhook(ctx, refunded.Payload, refunded.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var status, reason, hold, intent string
	var review bool
	var cents, otherRefund, notices int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,p.review_required,COALESCE(p.review_reason,''),p.provider_payment_id,p.refunded_cents,COALESCE(a.payment_hold_reason,''),
		(SELECT refunded_cents FROM pixshar_stripe_capture WHERE reference='pi_test_other_capture' AND payment_id=p.id),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='refunded')
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &review, &reason, &intent, &cents, &hold, &otherRefund, &notices); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || !active || status != "paid" || !review || reason != "adverse_payment_mismatch" || intent != "pi_test_original" || cents != 0 || hold != "refunded" || otherRefund != 2400 || notices != 0 {
		t.Fatalf("other capture: active=%v status=%q review=%v reason=%q intent=%q cents=%d hold=%q otherRefund=%d notices=%d error=%v", active, status, review, reason, intent, cents, hold, otherRefund, notices, err)
	}
}

func TestApprovedRefundBeforePaidWebhookCannotActivate(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	refunded := refundFixture(t, "evt_test_refund_first", payment, "pi_test_refund_first", 2400)
	if err := app.acceptStripePaidWebhook(ctx, refunded.Payload, refunded.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_paid_late", "pi_test_refund_first")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var status, reason, hold string
	var review bool
	if err := app.DB.QueryRow(ctx, `SELECT p.status,p.review_required,COALESCE(p.review_reason,''),COALESCE(a.payment_hold_reason,'')
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &review, &reason, &hold); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || active || status != "refunded" || !review || reason != "paid_after_adverse" || hold != "refunded" {
		t.Fatalf("late paid: active=%v status=%q review=%v reason=%q hold=%q error=%v", active, status, review, reason, hold, err)
	}
}

func TestApprovedAdverseWebhookRejectsInvalidEvidence(t *testing.T) {
	app, ctx, _, _, payment := adversePaymentFixture(t)
	object := func() map[string]interface{} {
		return map[string]interface{}{
			"id": "ch_test_wedding", "object": "charge", "livemode": false, "paid": true,
			"payment_intent": "pi_test_invalid", "currency": "eur", "amount": 2400, "amount_captured": 2400,
			"amount_refunded": 2400, "metadata": map[string]string{"payment_id": payment},
		}
	}
	wrongCurrency := object()
	wrongCurrency["currency"] = "usd"
	wrongAmount := object()
	wrongAmount["amount"], wrongAmount["amount_captured"], wrongAmount["amount_refunded"] = 2401, 2401, 2401
	missingOrder := object()
	missingOrder["metadata"] = map[string]string{}
	overRefund := object()
	overRefund["amount_refunded"] = 2401
	liveCharge := object()
	liveCharge["livemode"] = true
	unsigned := signedAdverseFixture(t, "evt_test_wrong_signature", "charge.refunded", object())
	if err := app.acceptStripePaidWebhook(ctx, unsigned.Payload, unsigned.Header, "whsec_wrong_fixture", true); err == nil {
		t.Fatal("refund with an invalid signature was accepted")
	}
	for index, data := range []map[string]interface{}{wrongCurrency, wrongAmount, missingOrder, overRefund, liveCharge} {
		fixture := signedAdverseFixture(t, "evt_test_invalid_"+string(rune('a'+index)), "charge.refunded", data)
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); err == nil {
			t.Fatalf("invalid refund fixture %d was accepted", index)
		}
	}
	var status string
	var held bool
	var captures, notices int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,a.payment_hold_reason IS NOT NULL,
		(SELECT count(*) FROM pixshar_stripe_capture WHERE payment_id=p.id),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id)
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &held, &captures, &notices); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || held || captures != 0 || notices != 0 {
		t.Fatalf("invalid refund changed payment: status=%q held=%v captures=%d notices=%d", status, held, captures, notices)
	}
}

func TestApprovedPartialRefundIsHeldForReview(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_partial_paid", "pi_test_partial")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	partial := refundFixture(t, "evt_test_partial", payment, "pi_test_partial", 400)
	if err := app.acceptStripePaidWebhook(ctx, partial.Payload, partial.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	var status, reason, hold string
	var review bool
	var cents, notices int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,p.review_required,COALESCE(p.review_reason,''),p.refunded_cents,COALESCE(a.payment_hold_reason,''),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='refunded')
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &review, &reason, &cents, &hold, &notices); err != nil {
		t.Fatal(err)
	}
	if status != "paid" || !review || reason != "partial_refund" || cents != 400 || hold != "refunded" || notices != 0 {
		t.Fatalf("partial refund: status=%q review=%v reason=%q cents=%d hold=%q notices=%d", status, review, reason, cents, hold, notices)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); !errors.Is(err, errPaymentHold) {
		t.Fatalf("partial refund upload admission=%v", err)
	}
	app.Mail = outboxMailer{dir: t.TempDir()}
	if err := app.sendPaymentNotification(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("partial refund sent a stale confirmation: %v", err)
	}
	full := refundFixture(t, "evt_test_full_after_partial", payment, "pi_test_partial", 2400)
	late := refundFixture(t, "evt_test_partial_late", payment, "pi_test_partial", 400)
	for _, fixture := range []*webhook.SignedPayload{full, late} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.DB.QueryRow(ctx, `SELECT status,refunded_cents FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &cents); err != nil || status != "refunded" || cents != 2400 {
		t.Fatalf("full then late partial: status=%q cents=%d error=%v", status, cents, err)
	}
}
