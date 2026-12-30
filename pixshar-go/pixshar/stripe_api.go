package pixshar

import (
	"errors"
	"io"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

var errCheckoutUnavailable = errors.New("checkout session needs reconciliation")

func AlbumPaymentState(r *web.Request, event string) *web.Response {
	a := From(r)
	if !a.HostedMode || !a.PaidAlbumsEnabled {
		return problem(404, "Not found")
	}
	value, err := object(r, `SELECT jsonb_build_object(
		'status',COALESCE(latest.status,CASE WHEN p.paid_at IS NULL THEN 'not_started' ELSE 'paid' END),
		'reviewRequired',COALESCE(latest.review_required,false),
		'checkoutAvailable',$2 AND p.paid_at IS NULL AND NOT COALESCE(latest.review_required,false)
			AND (latest.status IS NULL OR latest.status IN ('pending','failed','cancelled')),
		'receiptAvailable',p.paid_at IS NOT NULL AND EXISTS (SELECT 1 FROM pixshar_album_activation activation
			JOIN pixshar_checkout_payment paid ON paid.purchase_id=activation.purchase_id AND paid.provider_payment_id=activation.reference
			WHERE activation.purchase_id=p.id AND activation.method='stripe'),
		'supportEmail',$3::text)
		FROM pixshar_album_purchase p LEFT JOIN LATERAL (
			SELECT status,review_required FROM pixshar_checkout_payment WHERE purchase_id=p.id ORDER BY created_at DESC,id DESC LIMIT 1
		) latest ON true WHERE p.event_id=$1`, event, a.StripeTestCheckoutEnabled && a.stripeActivationReady, a.SupportEmail)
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
		var purchase string
		var paid bool
		if err := tx.QueryRow(r, `SELECT p.id,p.paid_at IS NOT NULL FROM event e JOIN pixshar_album_purchase p ON p.event_id=e.id
			WHERE e.id=$1 AND e.native_entitlement_required FOR UPDATE OF e`, event).Scan(&purchase, &paid); err != nil {
			return err
		}
		if paid {
			return errCheckoutUnavailable
		}
		var created time.Time
		var status string
		err := tx.QueryRow(r, `SELECT id,status,created_at FROM pixshar_checkout_payment
			WHERE purchase_id=$1 AND status IN ('pending','paid') ORDER BY created_at DESC LIMIT 1`, purchase).Scan(&payment, &status, &created)
		if err == nil {
			if status != "pending" || time.Since(created) >= 23*time.Hour {
				return errCheckoutUnavailable
			}
			return nil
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
		return problem(503, "Payment activation is not available")
	}
	payload, err := io.ReadAll(io.LimitReader(r.Body, 65537))
	if err != nil || len(payload) > 65536 {
		return problem(400, "Invalid webhook body")
	}
	if err := a.acceptStripePaidWebhook(r, payload, r.Header.Get("Stripe-Signature"), a.stripeWebhookSecret, true); err != nil {
		return problem(400, "Invalid payment event")
	}
	return jsonResponse(Object{"received": true})
}
