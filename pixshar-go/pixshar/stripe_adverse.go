package pixshar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type stripeAdversePayment struct {
	payment, session, intent, currency, status string
	amount, refunded                           int
}

func (a *App) acceptStripeAdverseEvent(ctx context.Context, eventID, eventType string, raw json.RawMessage) error {
	var adverse stripeAdversePayment
	switch eventType {
	case "checkout.session.async_payment_failed", "checkout.session.expired":
		var session stripePaidSession
		if err := json.Unmarshal(raw, &session); err != nil {
			return err
		}
		if session.Object != "checkout.session" || session.Livemode || session.Mode != "payment" ||
			session.ID == "" || session.Metadata["payment_id"] == "" || session.ClientReferenceID != session.Metadata["payment_id"] || session.PaymentStatus != "unpaid" {
			return errStripePaymentMismatch
		}
		adverse = stripeAdversePayment{payment: session.ClientReferenceID, session: session.ID, currency: session.Currency, amount: session.AmountTotal}
		if eventType == "checkout.session.expired" && session.Status == "expired" {
			adverse.status = "cancelled"
		} else if eventType == "checkout.session.async_payment_failed" && session.Status == "complete" {
			adverse.status = "failed"
		} else {
			return errStripePaymentMismatch
		}
	case "charge.refunded":
		var charge struct {
			ID             string            `json:"id"`
			Object         string            `json:"object"`
			Livemode       bool              `json:"livemode"`
			Paid           bool              `json:"paid"`
			PaymentIntent  string            `json:"payment_intent"`
			Currency       string            `json:"currency"`
			Amount         int               `json:"amount"`
			AmountCaptured int               `json:"amount_captured"`
			AmountRefunded int               `json:"amount_refunded"`
			Metadata       map[string]string `json:"metadata"`
		}
		if err := json.Unmarshal(raw, &charge); err != nil {
			return err
		}
		if charge.Object != "charge" || charge.Livemode || !charge.Paid || !strings.HasPrefix(charge.ID, "ch_") ||
			!strings.HasPrefix(charge.PaymentIntent, "pi_") || !paymentRefPattern.MatchString(charge.PaymentIntent) ||
			charge.Metadata["payment_id"] == "" || charge.Amount <= 0 || charge.AmountCaptured != charge.Amount ||
			charge.AmountRefunded <= 0 || charge.AmountRefunded > charge.AmountCaptured {
			return errStripePaymentMismatch
		}
		adverse = stripeAdversePayment{payment: charge.Metadata["payment_id"], intent: charge.PaymentIntent,
			currency: charge.Currency, amount: charge.Amount, refunded: charge.AmountRefunded, status: "refunded"}
	default:
		return errStripePaymentMismatch
	}
	return a.applyStripeAdversePayment(ctx, eventID, eventType, adverse)
}

func (a *App) applyStripeAdversePayment(ctx context.Context, eventID, eventType string, adverse stripeAdversePayment) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var album *string
		var purchase string
		if err := tx.QueryRow(ctx, `SELECT a.event_id,a.id FROM pixshar_checkout_payment p
			JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, adverse.payment).Scan(&album, &purchase); err != nil {
			return err
		}
		if album != nil {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id FROM event WHERE id=$1 AND native_entitlement_required FOR UPDATE`, *album).Scan(&locked); err != nil {
				return err
			}
		}
		var currentAlbum *string
		var paidAt *time.Time
		if err := tx.QueryRow(ctx, `SELECT event_id,paid_at FROM pixshar_album_purchase WHERE id=$1 FOR UPDATE`, purchase).Scan(&currentAlbum, &paidAt); err != nil {
			return err
		}
		if (album == nil) != (currentAlbum == nil) || (album != nil && *album != *currentAlbum) {
			return errStripePaymentMismatch
		}
		var status, currency, session string
		var intent, reconciledIntent *string
		var cents int
		if err := tx.QueryRow(ctx, `SELECT status,currency,gross_cents,COALESCE(provider_session_id,''),provider_payment_id,reconcile_paid_intent
			FROM pixshar_checkout_payment WHERE id=$1 AND purchase_id=$2 FOR UPDATE`, adverse.payment, purchase).
			Scan(&status, &currency, &cents, &session, &intent, &reconciledIntent); err != nil {
			return err
		}
		if !strings.EqualFold(currency, adverse.currency) || cents != adverse.amount ||
			(adverse.session != "" && session != "" && session != adverse.session) {
			return errStripePaymentMismatch
		}
		var seenPayment, seenType string
		err := tx.QueryRow(ctx, `SELECT payment_id,event_type FROM pixshar_stripe_event WHERE id=$1`, eventID).Scan(&seenPayment, &seenType)
		if err == nil {
			if seenPayment != adverse.payment || seenType != eventType {
				return errStripePaymentMismatch
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if adverse.intent != "" {
			if _, err := tx.Exec(ctx, `INSERT INTO pixshar_stripe_capture(reference,payment_id,gross_cents,currency)
				VALUES($1,$2,$3,$4) ON CONFLICT(reference) DO NOTHING`, adverse.intent, adverse.payment, cents, currency); err != nil {
				return err
			}
			var capturePayment string
			if err := tx.QueryRow(ctx, `SELECT payment_id FROM pixshar_stripe_capture WHERE reference=$1`, adverse.intent).Scan(&capturePayment); err != nil {
				return err
			}
			if capturePayment != adverse.payment {
				return errStripePaymentMismatch
			}
			if _, err := tx.Exec(ctx, `UPDATE pixshar_stripe_capture SET refunded_cents=GREATEST(refunded_cents,$2) WHERE reference=$1`, adverse.intent, adverse.refunded); err != nil {
				return err
			}
		}
		mismatch := adverse.intent != "" && ((intent != nil && *intent != adverse.intent) || (reconciledIntent != nil && *reconciledIntent != adverse.intent))
		partial := adverse.status == "refunded" && adverse.refunded < adverse.amount && status != "refunded"
		nextStatus := status
		if !mismatch && !partial && (adverse.status == "refunded" || status == "pending") {
			nextStatus = adverse.status
		}
		if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status=$2,
			provider_session_id=COALESCE(provider_session_id,NULLIF($3,'')),provider_payment_id=COALESCE(provider_payment_id,NULLIF($4,'')),
			refunded_cents=CASE WHEN $5 THEN refunded_cents ELSE GREATEST(refunded_cents,$7) END,review_required=review_required OR $5 OR $6,
			review_reason=CASE WHEN $5 THEN 'adverse_payment_mismatch' WHEN $6 THEN 'partial_refund' ELSE review_reason END,updated_at=now()
			WHERE id=$1`, adverse.payment, nextStatus, adverse.session, adverse.intent, mismatch, partial, adverse.refunded); err != nil {
			return err
		}
		if adverse.status == "refunded" || (adverse.status == "failed" && status == "pending" && paidAt == nil) {
			if _, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=CASE
				WHEN payment_hold_reason IN ('refunded','disputed') THEN payment_hold_reason ELSE $2 END WHERE id=$1`, purchase, adverse.status); err != nil {
				return err
			}
		}
		if !mismatch && nextStatus != status {
			if _, err := tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,$2) ON CONFLICT DO NOTHING`, adverse.payment, nextStatus); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO pixshar_stripe_event(id,payment_id,event_type) VALUES($1,$2,$3)`, eventID, adverse.payment, eventType)
		return err
	})
}
