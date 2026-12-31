package pixshar

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87/webhook"
)

var errStripePaymentMismatch = errors.New("Stripe payment does not match the pending order")

type stripePaidSession struct {
	ID                string            `json:"id"`
	Object            string            `json:"object"`
	Livemode          bool              `json:"livemode"`
	Mode              string            `json:"mode"`
	Status            string            `json:"status"`
	PaymentStatus     string            `json:"payment_status"`
	PaymentIntent     string            `json:"payment_intent"`
	Currency          string            `json:"currency"`
	AmountTotal       int               `json:"amount_total"`
	ClientReferenceID string            `json:"client_reference_id"`
	Metadata          map[string]string `json:"metadata"`
}

func (a *App) acceptStripePaidWebhook(ctx context.Context, payload []byte, signature, secret string, enabled bool) error {
	if !enabled || secret == "" {
		return errors.New("Stripe activation is disabled")
	}
	event, err := webhook.ConstructEventWithOptions(payload, signature, secret, webhook.ConstructEventOptions{IgnoreAPIVersionMismatch: true})
	if err != nil {
		return err
	}
	if event.Livemode || event.Object != "event" || event.ID == "" || event.Data == nil {
		return errStripePaymentMismatch
	}
	switch event.Type {
	case "checkout.session.async_payment_failed", "checkout.session.expired", "charge.refunded", "charge.dispute.created", "charge.dispute.updated", "charge.dispute.closed", "charge.dispute.funds_withdrawn", "charge.dispute.funds_reinstated":
		return a.acceptStripeAdverseEvent(ctx, event.ID, string(event.Type), event.Data.Raw)
	case "checkout.session.completed", "checkout.session.async_payment_succeeded":
	default:
		return nil
	}
	var session stripePaidSession
	if err := json.Unmarshal(event.Data.Raw, &session); err != nil {
		return err
	}
	payment := session.Metadata["payment_id"]
	if session.Object != "checkout.session" || session.Livemode || session.Mode != "payment" ||
		session.Status != "complete" || session.ID == "" || payment == "" || session.ClientReferenceID != payment {
		return errStripePaymentMismatch
	}
	if event.Type == "checkout.session.completed" && session.PaymentStatus == "unpaid" {
		return nil
	}
	if session.PaymentStatus != "paid" || !strings.HasPrefix(session.PaymentIntent, "pi_") || !paymentRefPattern.MatchString(session.PaymentIntent) {
		return errStripePaymentMismatch
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var album *string
		var purchase string
		if err := tx.QueryRow(ctx, `SELECT a.event_id,a.id FROM pixshar_checkout_payment p
			JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).Scan(&album, &purchase); err != nil {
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
		var status, currency, sessionID string
		var cents int
		var intent, reconciledIntent, existingReason *string
		var reviewRequired bool
		if err := tx.QueryRow(ctx, `SELECT status,currency,gross_cents,COALESCE(provider_session_id,''),provider_payment_id,reconcile_paid_intent,review_required,review_reason
			FROM pixshar_checkout_payment WHERE id=$1 AND purchase_id=$2 FOR UPDATE`, payment, purchase).
			Scan(&status, &currency, &cents, &sessionID, &intent, &reconciledIntent, &reviewRequired, &existingReason); err != nil {
			return err
		}
		// A timed-out creation can leave a signed paid event as the first durable record of its session.
		if (sessionID != "" && sessionID != session.ID) || !strings.EqualFold(currency, session.Currency) || cents != session.AmountTotal {
			return errStripePaymentMismatch
		}
		var recordedPayment string
		err := tx.QueryRow(ctx, `SELECT payment_id FROM pixshar_stripe_event WHERE id=$1`, event.ID).Scan(&recordedPayment)
		if err == nil {
			if recordedPayment != payment {
				return errStripePaymentMismatch
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO pixshar_stripe_capture(reference,payment_id,gross_cents,currency)
			VALUES($1,$2,$3,$4) ON CONFLICT(reference) DO NOTHING`, session.PaymentIntent, payment, cents, currency); err != nil {
			return err
		}
		var capturePayment string
		if err := tx.QueryRow(ctx, `SELECT payment_id FROM pixshar_stripe_capture WHERE reference=$1`, session.PaymentIntent).Scan(&capturePayment); err != nil {
			return err
		}
		if capturePayment != payment {
			return errStripePaymentMismatch
		}
		reason := ""
		nextStatus := "paid"
		switch {
		case status == "refunded" || status == "disputed":
			nextStatus, reason = status, "paid_after_adverse"
		case album == nil:
			reason = "album_deleted"
		case intent != nil && *intent != session.PaymentIntent:
			reason = "duplicate_capture"
		case reconciledIntent != nil && *reconciledIntent != session.PaymentIntent:
			reason = "provider_intent_mismatch"
		case reviewRequired && (existingReason == nil || *existingReason != "provider_paid_without_webhook"):
			if existingReason != nil {
				reason = *existingReason
			} else {
				reason = "reconciliation_required"
			}
		case status != "pending" && status != "paid":
			reason = "out_of_order_paid"
		case paidAt != nil:
			var method, reference string
			err := tx.QueryRow(ctx, `SELECT method,reference FROM pixshar_album_activation WHERE purchase_id=$1`, purchase).Scan(&method, &reference)
			if errors.Is(err, pgx.ErrNoRows) {
				reason = "missing_activation_record"
			} else if err != nil {
				return err
			} else if method != "stripe" || reference != session.PaymentIntent {
				reason = "duplicate_capture"
			}
		default:
			if _, err := activateLockedAlbumPayment(ctx, tx, purchase, *album, "stripe", session.PaymentIntent, nil); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status=$2,provider_payment_id=COALESCE(provider_payment_id,$3),
			review_required=$4,review_reason=NULLIF($5,''),provider_session_id=COALESCE(provider_session_id,$6),updated_at=now() WHERE id=$1`,
			payment, nextStatus, session.PaymentIntent, reason != "", reason, session.ID); err != nil {
			return err
		}
		if nextStatus == "paid" {
			if reason == "" {
				if _, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=NULL WHERE id=$1 AND payment_hold_reason='failed'`, purchase); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'paid') ON CONFLICT DO NOTHING`, payment); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `INSERT INTO pixshar_stripe_event(id,payment_id,event_type) VALUES($1,$2,$3)`, event.ID, payment, string(event.Type))
		return err
	})
}
