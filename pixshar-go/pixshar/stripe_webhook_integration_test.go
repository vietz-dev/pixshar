package pixshar

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	stripe "github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

func TestApprovedSignedPaymentActivatesOnce(t *testing.T) {
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive; rate pending seller confirmation")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_wedding' WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	const secret = "whsec_local_fixture_only"
	sign := func(eventID string, amount int, currency, sessionID, paymentStatus string) *webhook.SignedPayload {
		t.Helper()
		payload, err := json.Marshal(map[string]interface{}{
			"id": eventID, "object": "event", "api_version": stripe.APIVersion, "type": "checkout.session.completed",
			"livemode": false, "data": map[string]interface{}{"object": map[string]interface{}{
				"id": sessionID, "object": "checkout.session", "livemode": false, "mode": "payment", "status": "complete",
				"payment_status": paymentStatus, "payment_intent": "pi_test_wedding", "currency": currency, "amount_total": amount,
				"client_reference_id": payment, "metadata": map[string]string{"payment_id": payment},
			}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: secret})
	}
	valid := sign("evt_test_paid", 2400, "eur", "cs_test_wedding", "paid")
	if err := app.acceptStripePaidWebhook(ctx, valid.Payload, valid.Header, secret, false); err == nil {
		t.Fatal("disabled activation accepted a payment")
	}
	if err := app.acceptStripePaidWebhook(ctx, valid.Payload, valid.Header, "whsec_wrong_fixture", true); err == nil {
		t.Fatal("invalid signature accepted")
	}
	for i, invalid := range []*webhook.SignedPayload{
		sign("evt_test_bad_amount", 2401, "eur", "cs_test_wedding", "paid"),
		sign("evt_test_bad_currency", 2400, "usd", "cs_test_wedding", "paid"),
		sign("evt_test_bad_session", 2400, "eur", "cs_test_other", "paid"),
		sign("evt_test_unpaid", 2400, "eur", "cs_test_wedding", "unpaid"),
	} {
		if err := app.acceptStripePaidWebhook(ctx, invalid.Payload, invalid.Header, secret, true); err == nil {
			t.Fatalf("invalid payment fixture %d accepted", i)
		}
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || active {
		t.Fatalf("invalid payment activated album: active=%v error=%v", active, err)
	}
	if err := app.acceptStripePaidWebhook(ctx, valid.Payload, valid.Header, secret, true); err != nil {
		t.Fatal(err)
	}
	var paid time.Time
	if err := app.DB.QueryRow(ctx, `SELECT paid_at FROM pixshar_album_purchase WHERE id=$1`, purchase).Scan(&paid); err != nil {
		t.Fatal(err)
	}
	for _, fixture := range []*webhook.SignedPayload{valid, sign("evt_test_second_delivery", 2400, "eur", "cs_test_wedding", "paid")} {
		if err := app.acceptStripePaidWebhook(ctx, fixture.Payload, fixture.Header, secret, true); err != nil {
			t.Fatal(err)
		}
	}
	var paidAgain time.Time
	var count int
	if err := app.DB.QueryRow(ctx, `SELECT paid_at,(SELECT count(*) FROM pixshar_album_activation WHERE purchase_id=$1) FROM pixshar_album_purchase WHERE id=$1`, purchase).Scan(&paidAgain, &count); err != nil {
		t.Fatal(err)
	}
	if !paidAgain.Equal(paid) || count != 1 {
		t.Fatalf("activation restarted: before=%v after=%v records=%d", paid, paidAgain, count)
	}
	if err := app.DB.QueryRow(ctx, `SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=$1 AND kind='paid'`, payment).Scan(&count); err != nil || count != 1 {
		t.Fatalf("paid notifications = %d, error = %v; want one", count, err)
	}
}
