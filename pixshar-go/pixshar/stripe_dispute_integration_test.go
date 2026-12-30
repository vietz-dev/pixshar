package pixshar

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87/webhook"
)

func disputeFixture(t *testing.T, eventID, eventType, disputeID, intent, status, currency string, amount int) *webhook.SignedPayload {
	t.Helper()
	return signedAdverseFixture(t, eventID, eventType, map[string]interface{}{
		"id": disputeID, "object": "dispute", "livemode": false, "charge": "ch_test_disputed",
		"payment_intent": intent, "currency": currency, "amount": amount, "status": status,
	})
}

func TestApprovedDisputeHoldsUploadsWithoutDeletingMedia(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_dispute_paid", "pi_test_dispute")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	dispute := signedAdverseFixture(t, "evt_test_dispute", "charge.dispute.created", map[string]interface{}{
		"id": "du_test_wedding", "object": "dispute", "livemode": false, "charge": "py_test_disputed",
		"payment_intent": "pi_test_dispute", "currency": "eur", "amount": 2400, "status": "needs_response",
	})
	for range 2 {
		if err := app.acceptStripePaidWebhook(ctx, dispute.Payload, dispute.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, hold, disputeStatus string
	var closed bool
	var notices, photos int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,COALESCE(a.payment_hold_reason,''),d.status,d.closed,
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='disputed'),
		(SELECT count(*) FROM photo WHERE id=$2 AND "eventId"=a.event_id)
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		JOIN pixshar_stripe_dispute d ON d.payment_id=p.id WHERE p.id=$1`, payment, photo).
		Scan(&status, &hold, &disputeStatus, &closed, &notices, &photos); err != nil {
		t.Fatal(err)
	}
	if status != "disputed" || hold != "disputed" || disputeStatus != "needs_response" || closed || notices != 1 || photos != 1 {
		t.Fatalf("dispute: status=%q hold=%q providerStatus=%q closed=%v notices=%d photos=%d", status, hold, disputeStatus, closed, notices, photos)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); !errors.Is(err, errPaymentHold) {
		t.Fatalf("disputed upload admission=%v", err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); err != nil {
		t.Fatalf("disputed media access=%v", err)
	}
}

func TestApprovedDisputeUpdateBeforeCreationStillHolds(t *testing.T) {
	app, ctx, _, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_update_paid", "pi_test_update")
	update := disputeFixture(t, "evt_test_dispute_update", "charge.dispute.updated", "dp_test_update", "pi_test_update", "under_review", "eur", 2400)
	for _, fixture := range []*webhook.SignedPayload{paid, update} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, hold, providerStatus string
	if err := app.DB.QueryRow(ctx, `SELECT p.status,COALESCE(a.payment_hold_reason,''),d.status
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		JOIN pixshar_stripe_dispute d ON d.payment_id=p.id WHERE p.id=$1`, payment).Scan(&status, &hold, &providerStatus); err != nil {
		t.Fatal(err)
	}
	if status != "disputed" || hold != "disputed" || providerStatus != "under_review" {
		t.Fatalf("dispute update: status=%q hold=%q providerStatus=%q", status, hold, providerStatus)
	}
}

func TestApprovedClosedDisputeCannotBeReopenedByLateEvent(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_dispute_order_paid", "pi_test_dispute_order")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	closed := disputeFixture(t, "evt_test_dispute_closed", "charge.dispute.closed", "dp_test_order", "pi_test_dispute_order", "won", "eur", 2400)
	late := disputeFixture(t, "evt_test_dispute_late", "charge.dispute.created", "dp_test_order", "pi_test_dispute_order", "needs_response", "eur", 2400)
	for _, fixture := range []*webhook.SignedPayload{closed, late, paid} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, reason, hold, disputeStatus string
	var review, isClosed bool
	if err := app.DB.QueryRow(ctx, `SELECT p.status,p.review_required,COALESCE(p.review_reason,''),COALESCE(a.payment_hold_reason,''),d.status,d.closed
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		JOIN pixshar_stripe_dispute d ON d.payment_id=p.id WHERE p.id=$1`, payment).
		Scan(&status, &review, &reason, &hold, &disputeStatus, &isClosed); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || !active || status != "disputed" || !review || reason != "dispute_closed_requires_review" || hold != "disputed" || disputeStatus != "won" || !isClosed {
		t.Fatalf("late dispute: active=%v status=%q review=%v reason=%q hold=%q providerStatus=%q closed=%v error=%v", active, status, review, reason, hold, disputeStatus, isClosed, err)
	}
}

func TestApprovedConflictingDisputeOutcomesRequireReview(t *testing.T) {
	app, ctx, _, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_conflicting_paid", "pi_test_conflicting")
	won := disputeFixture(t, "evt_test_conflicting_won", "charge.dispute.closed", "dp_test_conflicting", "pi_test_conflicting", "won", "eur", 2400)
	lost := disputeFixture(t, "evt_test_conflicting_lost", "charge.dispute.closed", "dp_test_conflicting", "pi_test_conflicting", "lost", "eur", 2400)
	for _, fixture := range []*webhook.SignedPayload{paid, won, lost} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, hold, providerStatus string
	var review, closed bool
	if err := app.DB.QueryRow(ctx, `SELECT p.status,p.review_required,COALESCE(a.payment_hold_reason,''),d.status,d.closed
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		JOIN pixshar_stripe_dispute d ON d.payment_id=p.id WHERE p.id=$1`, payment).
		Scan(&status, &review, &hold, &providerStatus, &closed); err != nil {
		t.Fatal(err)
	}
	if status != "disputed" || !review || hold != "disputed" || providerStatus != "conflicting_closed" || !closed {
		t.Fatalf("conflicting dispute: status=%q review=%v hold=%q providerStatus=%q closed=%v", status, review, hold, providerStatus, closed)
	}
}

func TestApprovedDisputeCannotUndoRefund(t *testing.T) {
	app, ctx, _, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_refund_dispute_paid", "pi_test_refund_dispute")
	refund := refundFixture(t, "evt_test_refund_dispute", payment, "pi_test_refund_dispute", 2400)
	dispute := disputeFixture(t, "evt_test_dispute_after_refund", "charge.dispute.created", "dp_test_after_refund", "pi_test_refund_dispute", "needs_response", "eur", 2400)
	for _, fixture := range []*webhook.SignedPayload{paid, refund, dispute} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); err != nil {
			t.Fatal(err)
		}
	}
	var status, hold string
	var cents, disputes, notices int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,COALESCE(a.payment_hold_reason,''),p.refunded_cents,
		(SELECT count(*) FROM pixshar_stripe_dispute WHERE payment_id=p.id),
		(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=p.id AND kind='disputed')
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &hold, &cents, &disputes, &notices); err != nil {
		t.Fatal(err)
	}
	if status != "refunded" || hold != "refunded" || cents != 2400 || disputes != 1 || notices != 0 {
		t.Fatalf("dispute after refund: status=%q hold=%q cents=%d disputes=%d notices=%d", status, hold, cents, disputes, notices)
	}
}

func TestApprovedDisputeBeforePaidWebhookCannotActivate(t *testing.T) {
	app, ctx, event, _, payment := adversePaymentFixture(t)
	fixture := disputeFixture(t, "evt_test_dispute_first", "charge.dispute.created", "dp_test_first", "pi_test_dispute_first", "needs_response", "eur", 2400)
	verified, err := webhook.ConstructEvent(fixture.Payload, fixture.Header, "whsec_local_fixture_only")
	if err != nil {
		t.Fatal(err)
	}
	var dispute stripeDispute
	if err := json.Unmarshal(verified.Data.Raw, &dispute); err != nil {
		t.Fatal(err)
	}
	chargeFixture := signedAdverseFixture(t, "evt_test_charge_evidence", "charge.succeeded", map[string]interface{}{
		"id": dispute.Charge, "object": "charge", "livemode": false, "paid": true, "payment_intent": dispute.PaymentIntent,
		"currency": "eur", "amount": 2400, "amount_captured": 2400, "amount_refunded": 0,
		"metadata": map[string]string{"payment_id": payment},
	})
	chargeEvent, err := webhook.ConstructEvent(chargeFixture.Payload, chargeFixture.Header, "whsec_local_fixture_only")
	if err != nil {
		t.Fatal(err)
	}
	var charge stripeCharge
	if err := json.Unmarshal(chargeEvent.Data.Raw, &charge); err != nil {
		t.Fatal(err)
	}
	adverse := stripeAdversePayment{payment: charge.Metadata["payment_id"], intent: charge.PaymentIntent, currency: charge.Currency,
		amount: charge.Amount, status: "disputed", disputeID: dispute.ID, chargeID: dispute.Charge,
		disputeStatus: dispute.Status, disputeAmount: dispute.Amount}
	if err := app.applyStripeAdversePayment(ctx, verified.ID, string(verified.Type), adverse); err != nil {
		t.Fatal(err)
	}
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_dispute_paid_late", dispute.PaymentIntent)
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
	if err != nil || active || status != "disputed" || !review || reason != "paid_after_adverse" || hold != "disputed" {
		t.Fatalf("dispute then paid: active=%v status=%q review=%v reason=%q hold=%q error=%v", active, status, review, reason, hold, err)
	}
}

func TestApprovedDisputeRejectsInvalidEvidence(t *testing.T) {
	app, ctx, _, _, payment := adversePaymentFixture(t)
	paid := signedPaidOrderFixture(t, payment, "cs_test_adverse", "evt_test_invalid_dispute_paid", "pi_test_invalid_dispute")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	wrongCurrency := disputeFixture(t, "evt_test_dispute_currency", "charge.dispute.created", "dp_test_currency", "pi_test_invalid_dispute", "needs_response", "usd", 2400)
	tooLarge := disputeFixture(t, "evt_test_dispute_amount", "charge.dispute.created", "dp_test_amount", "pi_test_invalid_dispute", "needs_response", "eur", 2401)
	for _, fixture := range []*webhook.SignedPayload{wrongCurrency, tooLarge} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); !errors.Is(err, errStripePaymentMismatch) {
			t.Fatalf("invalid dispute accepted: %v", err)
		}
	}
	unsigned := disputeFixture(t, "evt_test_dispute_unsigned", "charge.dispute.created", "dp_test_unsigned", "pi_test_invalid_dispute", "needs_response", "eur", 2400)
	if err := app.acceptStripePaidWebhook(ctx, unsigned.Payload, "t=0,v1=invalid", "whsec_local_fixture_only", true); err == nil {
		t.Fatal("unsigned dispute was accepted")
	}
	var status string
	var held bool
	if err := app.DB.QueryRow(ctx, `SELECT p.status,a.payment_hold_reason IS NOT NULL FROM pixshar_checkout_payment p
		JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).Scan(&status, &held); err != nil {
		t.Fatal(err)
	}
	if status != "paid" || held {
		t.Fatalf("invalid dispute changed payment: status=%q held=%v", status, held)
	}
}

func TestApprovedDisputeRejectsIncompleteStripeMockCharge(t *testing.T) {
	endpoint := stripeMockEndpoint(t)
	app, ctx, event, _, payment := adversePaymentFixture(t)
	app.stripeCheckout = stripeCheckoutClient{endpoint: endpoint, key: "sk_test_fixture"}
	charge, err := app.stripeCheckout.retrieveCharge(ctx, "py_test_wedding")
	if err != nil || charge.ID != "py_test_wedding" || charge.Object != "charge" {
		t.Fatalf("non-card mock lookup: charge=%#v error=%v", charge, err)
	}
	fixture := disputeFixture(t, "evt_test_unknown_dispute", "charge.dispute.created", "dp_test_unknown", "", "needs_response", "eur", 2400)
	if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, "whsec_local_fixture_only", true); !errors.Is(err, errStripePaymentMismatch) {
		t.Fatalf("incomplete mock charge error=%v", err)
	}
	var status string
	var held bool
	var disputes int
	if err := app.DB.QueryRow(ctx, `SELECT p.status,a.payment_hold_reason IS NOT NULL,
		(SELECT count(*) FROM pixshar_stripe_dispute WHERE payment_id=p.id)
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).
		Scan(&status, &held, &disputes); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || active || status != "pending" || held || disputes != 0 {
		t.Fatalf("unmatched dispute: active=%v status=%q held=%v disputes=%d error=%v", active, status, held, disputes, err)
	}
}
