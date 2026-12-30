package pixshar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type stripeReconciliationClaim struct {
	payment, session, token string
}

func (a *App) claimStripeReconciliation(ctx context.Context) (stripeReconciliationClaim, error) {
	claim := stripeReconciliationClaim{token: ID()}
	err := a.DB.QueryRow(ctx, `WITH next AS (
		SELECT id FROM pixshar_checkout_payment
		WHERE status='pending' AND provider_session_id IS NOT NULL AND reconcile_next_at<=clock_timestamp()
		AND (reconcile_lease_until IS NULL OR reconcile_lease_until<=clock_timestamp())
		ORDER BY reconcile_next_at,id FOR UPDATE SKIP LOCKED LIMIT 1
	) UPDATE pixshar_checkout_payment p SET reconcile_claim=$1,reconcile_lease_until=clock_timestamp()+interval '3 minutes'
		FROM next WHERE p.id=next.id RETURNING p.id,p.provider_session_id`, claim.token).Scan(&claim.payment, &claim.session)
	return claim, err
}

func (c stripeCheckoutClient) retrieveSession(ctx context.Context, id string) (stripePaidSession, error) {
	var session stripePaidSession
	if !strings.HasPrefix(c.key, "sk_test_") || !strings.HasPrefix(id, "cs_test_") || !paymentRefPattern.MatchString(id) {
		return session, errors.New("invalid test checkout configuration")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/checkout/sessions/"+url.PathEscape(id), nil)
	if err != nil {
		return session, err
	}
	req.SetBasicAuth(c.key, "")
	client := c.http
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(req)
	if err != nil {
		return session, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return session, fmt.Errorf("Stripe session lookup returned HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&session); err != nil {
		return session, err
	}
	return session, nil
}

func (a *App) reconcileStripePayment(ctx context.Context) error {
	if !a.HostedMode || !a.PaidAlbumsEnabled || !a.StripeTestCheckoutEnabled {
		return pgx.ErrNoRows
	}
	claim, err := a.claimStripeReconciliation(ctx)
	if err != nil {
		return err
	}
	session, err := a.stripeCheckout.retrieveSession(ctx, claim.session)
	if err == nil {
		err = a.applyStripeReconciliation(ctx, claim, session)
	}
	if err != nil {
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, updateErr := a.DB.Exec(finish, `UPDATE pixshar_checkout_payment SET reconcile_claim=NULL,reconcile_lease_until=NULL,
			reconcile_next_at=clock_timestamp()+interval '15 minutes' WHERE id=$1 AND reconcile_claim=$2`, claim.payment, claim.token)
		return errors.Join(err, updateErr)
	}
	return nil
}

func (a *App) applyStripeReconciliation(ctx context.Context, claim stripeReconciliationClaim, session stripePaidSession) error {
	if session.ID != claim.session || session.Object != "checkout.session" || session.Livemode || session.Mode != "payment" ||
		session.ClientReferenceID != claim.payment || session.Metadata["payment_id"] != claim.payment {
		return errStripePaymentMismatch
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var album *string
		var purchase string
		if err := tx.QueryRow(ctx, `SELECT a.event_id,a.id FROM pixshar_checkout_payment p
			JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, claim.payment).Scan(&album, &purchase); err != nil {
			return err
		}
		if album != nil {
			var locked string
			if err := tx.QueryRow(ctx, `SELECT id FROM event WHERE id=$1 AND native_entitlement_required FOR UPDATE`, *album).Scan(&locked); err != nil {
				return err
			}
		}
		var currentAlbum *string
		if err := tx.QueryRow(ctx, `SELECT event_id FROM pixshar_album_purchase WHERE id=$1 FOR UPDATE`, purchase).Scan(&currentAlbum); err != nil {
			return err
		}
		if (album == nil) != (currentAlbum == nil) || (album != nil && *album != *currentAlbum) {
			return errStripePaymentMismatch
		}
		var currency string
		var cents int
		var review bool
		err := tx.QueryRow(ctx, `SELECT currency,gross_cents,review_required FROM pixshar_checkout_payment
			WHERE id=$1 AND status='pending' AND provider_session_id=$2 AND reconcile_claim=$3
			AND reconcile_lease_until>clock_timestamp() FOR UPDATE`, claim.payment, claim.session, claim.token).Scan(&currency, &cents, &review)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !strings.EqualFold(currency, session.Currency) || cents != session.AmountTotal {
			return errStripePaymentMismatch
		}
		switch {
		case session.Status == "expired" && session.PaymentStatus == "unpaid" && !review:
			if _, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET status='cancelled',checkout_url=NULL,
				reconcile_claim=NULL,reconcile_lease_until=NULL,updated_at=now() WHERE id=$1`, claim.payment); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `INSERT INTO pixshar_payment_notification(payment_id,kind) VALUES($1,'cancelled') ON CONFLICT DO NOTHING`, claim.payment)
			return err
		case session.Status == "complete" && session.PaymentStatus == "paid":
			if !strings.HasPrefix(session.PaymentIntent, "pi_") || !paymentRefPattern.MatchString(session.PaymentIntent) {
				return errStripePaymentMismatch
			}
			_, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET review_required=true,
				review_reason=CASE WHEN reconcile_paid_intent IS NOT NULL AND reconcile_paid_intent<>$2 THEN 'provider_intent_mismatch'
					WHEN review_required THEN review_reason ELSE 'provider_paid_without_webhook' END,
				reconcile_paid_intent=COALESCE(reconcile_paid_intent,$2),
				reconcile_claim=NULL,reconcile_lease_until=NULL,reconcile_next_at=clock_timestamp()+interval '1 hour',updated_at=now()
				WHERE id=$1`, claim.payment, session.PaymentIntent)
			return err
		case (session.Status == "open" || session.Status == "complete") && session.PaymentStatus == "unpaid":
			_, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET reconcile_claim=NULL,reconcile_lease_until=NULL,
				reconcile_next_at=clock_timestamp()+interval '15 minutes' WHERE id=$1`, claim.payment)
			return err
		default:
			return errStripePaymentMismatch
		}
	})
}
