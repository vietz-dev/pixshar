package pixshar

import (
	"errors"
	"io"
	"net/url"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

var errCheckoutUnavailable = errors.New("checkout session needs reconciliation")

const latestCheckoutAttemptSQL = ` LEFT JOIN LATERAL (
	SELECT status,review_required FROM pixshar_checkout_payment
	WHERE purchase_id=p.id ORDER BY created_at DESC,id DESC LIMIT 1
) latest ON true`

// A capture can survive a later refund or dispute status and an unactivated album.
const checkoutAvailableSQL = `p.paid_at IS NULL AND NOT COALESCE(latest.review_required,false)
	AND COALESCE(p.payment_hold_reason,'') NOT IN ('refunded','disputed')
	AND (latest.status IS NULL OR latest.status IN ('pending','failed','cancelled'))
	AND NOT EXISTS (SELECT 1 FROM pixshar_checkout_payment attempt WHERE attempt.purchase_id=p.id
		AND (attempt.status='paid' OR EXISTS (SELECT 1 FROM pixshar_stripe_capture capture WHERE capture.payment_id=attempt.id)
			OR (attempt.status='pending' AND (attempt.review_required OR (attempt.provider_session_id IS NOT NULL
				AND attempt.created_at<=clock_timestamp()-interval '23 hours')))))`

func AlbumPaymentState(r *web.Request, event string) *web.Response {
	a := From(r)
	if !a.HostedMode || !a.PaidAlbumsEnabled {
		return problem(404, "Not found")
	}
	value, err := object(r, `SELECT jsonb_build_object(
		'status',COALESCE(latest.status,CASE WHEN p.paid_at IS NULL THEN 'not_started' ELSE 'paid' END),
		'reviewRequired',COALESCE(latest.review_required,false),
		'checkoutAvailable',$2 AND (`+checkoutAvailableSQL+`),
		'receiptAvailable',p.paid_at IS NOT NULL AND EXISTS (SELECT 1 FROM pixshar_album_activation activation
			JOIN pixshar_checkout_payment paid ON paid.purchase_id=activation.purchase_id AND paid.provider_payment_id=activation.reference
			WHERE activation.purchase_id=p.id AND activation.method='stripe'),
		'supportEmail',$3::text)
		FROM pixshar_album_purchase p`+latestCheckoutAttemptSQL+` WHERE p.event_id=$1`, event, a.StripeTestCheckoutEnabled, a.SupportEmail)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Album purchase not found")
	}
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func StartStripeCheckout(r *web.Request, event string) *web.Response {
	a := From(r)
	if !a.HostedMode || !a.PaidAlbumsEnabled || !a.StripeTestCheckoutEnabled {
		return problem(404, "Not found")
	}
	if response := throttle(r, "stripe-checkout:"+event, 30); response != nil {
		return response
	}
	var payment string
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var locked, purchase string
		if err := tx.QueryRow(r, `SELECT id FROM event WHERE id=$1 AND native_entitlement_required FOR UPDATE`, event).Scan(&locked); err != nil {
			return err
		}
		var available bool
		if err := tx.QueryRow(r, `SELECT p.id,(`+checkoutAvailableSQL+`)
			FROM pixshar_album_purchase p`+latestCheckoutAttemptSQL+` WHERE p.event_id=$1 FOR UPDATE OF p`, event).
			Scan(&purchase, &available); err != nil {
			return err
		}
		if !available {
			return errCheckoutUnavailable
		}
		var fresh, sessionless bool
		err := tx.QueryRow(r, `SELECT id,created_at>clock_timestamp()-interval '23 hours',provider_session_id IS NULL
			FROM pixshar_checkout_payment WHERE purchase_id=$1 AND status='pending'`, purchase).Scan(&payment, &fresh, &sessionless)
		if err == nil {
			if !fresh && !sessionless {
				return errCheckoutUnavailable
			}
			if fresh {
				return nil
			}
			if _, err := tx.Exec(r, `UPDATE pixshar_checkout_payment SET status='cancelled',updated_at=clock_timestamp()
				WHERE id=$1 AND status='pending' AND provider_session_id IS NULL`, payment); err != nil {
				return err
			}
			payment, err = createCheckoutPayment(r, tx, purchase, a.stripeTaxBasis)
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		payment, err = createCheckoutPayment(r, tx, purchase, a.stripeTaxBasis)
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return problem(404, "Album purchase not found")
	case errors.Is(err, errCheckoutUnavailable):
		return problem(409, "Payment requires reconciliation")
	case err != nil:
		return failure(err)
	}
	link := a.Origin + "/admin/events/" + url.PathEscape(event)
	session, err := a.createCheckoutSession(r, a.stripeCheckout, payment, link+"?checkout=success", link+"?checkout=cancelled")
	if errors.Is(err, errCheckoutUnavailable) {
		return problem(409, "Payment requires reconciliation")
	}
	if err != nil {
		return problem(503, "Checkout is temporarily unavailable")
	}
	return jsonResponse(Object{"url": session.URL})
}

func StripeWebhook(r *web.Request) *web.Response {
	a := From(r)
	if !a.HostedMode || !a.PaidAlbumsEnabled || !a.StripeTestCheckoutEnabled {
		return problem(404, "Not found")
	}
	if !a.stripeActivationReady {
		a.count(`pixshar_webhook_requests_total{result="unavailable"}`)
		return problem(503, "Payment activation is not available")
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(payload) > 65536 {
		a.count(`pixshar_webhook_requests_total{result="invalid_body"}`)
		return problem(400, "Invalid webhook body")
	}
	if err := a.acceptStripePaidWebhook(r, payload, r.Header.Get("Stripe-Signature"), a.stripeWebhookSecret, true); err != nil {
		a.count(`pixshar_webhook_requests_total{result="rejected"}`)
		return problem(400, "Invalid payment event")
	}
	a.count(`pixshar_webhook_requests_total{result="accepted"}`)
	return jsonResponse(Object{"received": true})
}
