package pixshar

import (
	"encoding/json"
	"errors"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	stripe "github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

func reconciliationFixture(t *testing.T, status, paymentStatus, payment, sessionID, eventID, intent string) (*webhook.SignedPayload, stripePaidSession) {
	t.Helper()
	eventType := "checkout.session.expired"
	if status == "complete" {
		eventType = "checkout.session.completed"
	}
	payload, err := json.Marshal(map[string]interface{}{
		"id": eventID, "object": "event", "api_version": stripe.APIVersion, "type": eventType,
		"livemode": false, "data": map[string]interface{}{"object": map[string]interface{}{
			"id": sessionID, "object": "checkout.session", "livemode": false, "mode": "payment", "status": status,
			"payment_status": paymentStatus, "payment_intent": intent, "currency": "eur", "amount_total": 2400,
			"client_reference_id": payment, "metadata": map[string]string{"payment_id": payment},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	signed := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: payload, Secret: "whsec_local_fixture_only"})
	event, err := webhook.ConstructEvent(signed.Payload, signed.Header, "whsec_local_fixture_only")
	if err != nil {
		t.Fatal(err)
	}
	var session stripePaidSession
	if err := json.Unmarshal(event.Data.Raw, &session); err != nil {
		t.Fatal(err)
	}
	return signed, session
}

func TestApprovedReconciliationExpiresUnpaidSessionsWithoutDuplicateAttempts(t *testing.T) {
	app, ctx, _, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_expired' WHERE id=$1`, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, session := reconciliationFixture(t, "expired", "unpaid", payment, "cs_test_expired", "evt_test_expired", "")
	claim, err := app.claimStripeReconciliation(ctx)
	if err != nil || claim.payment != payment {
		t.Fatalf("claim = %#v, error = %v", claim, err)
	}
	if err := app.applyStripeReconciliation(ctx, claim, session); err != nil {
		t.Fatal(err)
	}
	if err := app.applyStripeReconciliation(ctx, claim, session); err != nil {
		t.Fatal(err)
	}
	var status string
	var notifications int
	if err := app.DB.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=$1 AND kind='cancelled')
		FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &notifications); err != nil {
		t.Fatal(err)
	}
	if status != "cancelled" || notifications != 1 {
		t.Fatalf("expired session: status=%q notifications=%d", status, notifications)
	}
	var next string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		next, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	}); err != nil || next == payment || next == "" {
		t.Fatalf("replacement attempt = %q, error = %v", next, err)
	}
}

func TestApprovedReconciliationWaitsForSignedPaidWebhook(t *testing.T) {
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_reconciled' WHERE id=$1`, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_, session := reconciliationFixture(t, "complete", "paid", payment, "cs_test_reconciled", "evt_test_reconciled", "pi_test_reconciled")
	claim, err := app.claimStripeReconciliation(ctx)
	if err != nil || claim.payment != payment {
		t.Fatalf("claim = %#v, error = %v", claim, err)
	}
	if err := app.applyStripeReconciliation(ctx, claim, session); err != nil {
		t.Fatal(err)
	}
	var status, reason string
	var review bool
	if err := app.DB.QueryRow(ctx, `SELECT status,review_required,review_reason FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &review, &reason); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || active || status != "pending" || !review || reason != "provider_paid_without_webhook" {
		t.Fatalf("provider paid: status=%q review=%v reason=%q active=%v error=%v", status, review, reason, active, err)
	}
	paid := signedPaidOrderFixture(t, payment, "cs_test_reconciled", "evt_test_reconciled_paid", "pi_test_reconciled")
	if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
		t.Fatal(err)
	}
	active, _, err = albumAccess(ctx, app.DB, event)
	if err != nil || !active {
		t.Fatalf("verified paid webhook: active=%v error=%v", active, err)
	}
}

func TestApprovedReconciliationHoldsChangedPaymentIntent(t *testing.T) {
	for _, changedProvider := range []bool{false, true} {
		name := "webhook"
		if changedProvider {
			name = "provider"
		}
		t.Run(name, func(t *testing.T) {
			app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
			var payment string
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
				var err error
				payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
				if err != nil {
					return err
				}
				_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_intent' WHERE id=$1`, payment)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			_, session := reconciliationFixture(t, "complete", "paid", payment, "cs_test_intent", "evt_test_intent", "pi_test_first")
			claim, err := app.claimStripeReconciliation(ctx)
			if err != nil || claim.payment != payment {
				t.Fatalf("claim = %#v, error = %v", claim, err)
			}
			if err := app.applyStripeReconciliation(ctx, claim, session); err != nil {
				t.Fatal(err)
			}
			intent := "pi_test_changed"
			if changedProvider {
				if _, err := app.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET reconcile_next_at=now() WHERE id=$1`, payment); err != nil {
					t.Fatal(err)
				}
				claim, err = app.claimStripeReconciliation(ctx)
				if err != nil || claim.payment != payment {
					t.Fatalf("second claim = %#v, error = %v", claim, err)
				}
				_, changed := reconciliationFixture(t, "complete", "paid", payment, "cs_test_intent", "evt_test_changed", intent)
				if err := app.applyStripeReconciliation(ctx, claim, changed); err != nil {
					t.Fatal(err)
				}
				intent = "pi_test_first"
			}
			paid := signedPaidOrderFixture(t, payment, "cs_test_intent", "evt_test_intent_paid", intent)
			if err := app.acceptStripePaidWebhook(ctx, paid.Payload, paid.Header, "whsec_local_fixture_only", true); err != nil {
				t.Fatal(err)
			}
			var reason string
			var review bool
			if err := app.DB.QueryRow(ctx, `SELECT review_required,COALESCE(review_reason,'') FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&review, &reason); err != nil {
				t.Fatal(err)
			}
			active, _, err := albumAccess(ctx, app.DB, event)
			if err != nil || active || !review || reason != "provider_intent_mismatch" {
				t.Fatalf("changed %s intent: review=%v reason=%q active=%v error=%v", name, review, reason, active, err)
			}
		})
	}
}

func TestApprovedReconciliationFencesStaleClaims(t *testing.T) {
	app, ctx, _, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_fenced' WHERE id=$1`, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	claim, err := app.claimStripeReconciliation(ctx)
	if err != nil || claim.payment != payment {
		t.Fatalf("claim = %#v, error = %v", claim, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET reconcile_claim='anotherworker' WHERE id=$1`, payment); err != nil {
		t.Fatal(err)
	}
	_, session := reconciliationFixture(t, "expired", "unpaid", payment, "cs_test_fenced", "evt_test_fenced", "")
	if err := app.applyStripeReconciliation(ctx, claim, session); err != nil {
		t.Fatal(err)
	}
	var status string
	var notifications int
	if err := app.DB.QueryRow(ctx, `SELECT status,(SELECT count(*) FROM pixshar_payment_notification WHERE payment_id=$1)
		FROM pixshar_checkout_payment WHERE id=$1`, payment).Scan(&status, &notifications); err != nil {
		t.Fatal(err)
	}
	if status != "pending" || notifications != 0 {
		t.Fatalf("stale claim: status=%q notifications=%d", status, notifications)
	}
}

func TestApprovedReconciliationClaimsOneWorker(t *testing.T) {
	app, ctx, _, purchase, _, _ := pendingPurchaseFixture(t)
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id='cs_test_concurrent' WHERE id=$1`, payment)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	type result struct {
		claim stripeReconciliationClaim
		err   error
	}
	results := make(chan result, 4)
	var workers sync.WaitGroup
	for range 4 {
		workers.Add(1)
		go func() {
			defer workers.Done()
			claim, err := app.claimStripeReconciliation(ctx)
			results <- result{claim, err}
		}()
	}
	workers.Wait()
	close(results)
	claimed := 0
	for result := range results {
		if result.err == nil && result.claim.payment == payment {
			claimed++
		} else if !errors.Is(result.err, pgx.ErrNoRows) {
			t.Fatalf("claim = %#v, error = %v", result.claim, result.err)
		}
	}
	if claimed != 1 {
		t.Fatalf("workers claimed the same session %d times, want one", claimed)
	}
	if claim, err := app.claimStripeReconciliation(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("live lease was claimed again: claim=%#v error=%v", claim, err)
	}
}

func TestApprovedReconciliationRejectsIncompleteStripeMockState(t *testing.T) {
	endpoint := stripeMockEndpoint(t)
	app, ctx, event, purchase, _, _ := pendingPurchaseFixture(t)
	app.HostedMode, app.PaidAlbumsEnabled, app.StripeTestCheckoutEnabled = true, true, true
	app.stripeCheckout = stripeCheckoutClient{endpoint: endpoint, key: "sk_test_fixture"}
	var payment string
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		var err error
		payment, err = createCheckoutPayment(ctx, tx, purchase, "Germany; VAT-inclusive")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.createCheckoutSession(ctx, app.stripeCheckout, payment, "https://pixshar-checkout.localhost/success", "https://pixshar-checkout.localhost/cancel"); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcileStripePayment(ctx); !errors.Is(err, errStripePaymentMismatch) {
		t.Fatalf("incomplete mock provider state error = %v", err)
	}
	var status string
	var claimed, retry bool
	if err := app.DB.QueryRow(ctx, `SELECT status,reconcile_claim IS NOT NULL,reconcile_next_at>now() FROM pixshar_checkout_payment WHERE id=$1`, payment).
		Scan(&status, &claimed, &retry); err != nil {
		t.Fatal(err)
	}
	active, _, err := albumAccess(ctx, app.DB, event)
	if err != nil || active || status != "pending" || claimed || !retry {
		t.Fatalf("incomplete provider state: status=%q claim=%v retry=%v active=%v error=%v", status, claimed, retry, active, err)
	}
}
