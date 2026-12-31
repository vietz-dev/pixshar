package pixshar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

type stripeCheckoutClient struct {
	endpoint        string
	key             string
	http            *http.Client
	automaticTax    bool
	invoiceCreation bool
}

type stripeRequestError struct {
	status int
	kind   string
	code   string
}

func (e *stripeRequestError) Error() string {
	return fmt.Sprintf("Stripe checkout returned HTTP %d (%s: %s)", e.status, e.kind, e.code)
}

func stripeErrorToken(value string) string {
	if len(value) > 80 {
		return ""
	}
	for _, c := range value {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '_' {
			return ""
		}
	}
	return value
}

type stripeCheckoutSession struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

func (a *App) createCheckoutSession(ctx context.Context, client stripeCheckoutClient, payment, successURL, cancelURL string) (stripeCheckoutSession, error) {
	if !strings.HasPrefix(client.key, "sk_test_") {
		return stripeCheckoutSession{}, errors.New("Stripe checkout requires a test key")
	}
	var event *string
	if err := a.DB.QueryRow(ctx, `SELECT a.event_id FROM pixshar_checkout_payment p
		JOIN pixshar_album_purchase a ON a.id=p.purchase_id WHERE p.id=$1`, payment).Scan(&event); err != nil {
		return stripeCheckoutSession{}, err
	}
	if event == nil {
		return stripeCheckoutSession{}, pgx.ErrNoRows
	}
	var session stripeCheckoutSession
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM event WHERE id=$1 AND native_entitlement_required FOR UPDATE`, *event).Scan(&locked); err != nil {
			return err
		}
		var cents, days int
		var bytes int64
		var sessionID, sessionURL *string
		var fresh, available bool
		err := tx.QueryRow(ctx, `SELECT attempt.gross_cents,p.original_bytes,p.term_days,attempt.provider_session_id,attempt.checkout_url,
			attempt.created_at>clock_timestamp()-interval '23 hours',(`+checkoutAvailableSQL+`)
			FROM pixshar_checkout_payment attempt JOIN pixshar_album_purchase p ON p.id=attempt.purchase_id`+latestCheckoutAttemptSQL+`
			WHERE attempt.id=$1 AND attempt.status='pending' AND p.event_id=$2
			AND attempt.buyer_user_id IS NOT NULL AND attempt.buyer_email IS NOT NULL FOR UPDATE OF p,attempt`, payment, *event).
			Scan(&cents, &bytes, &days, &sessionID, &sessionURL, &fresh, &available)
		if errors.Is(err, pgx.ErrNoRows) {
			return errCheckoutUnavailable
		}
		if err != nil {
			return err
		}
		if !fresh || !available {
			return errCheckoutUnavailable
		}
		if sessionID != nil && sessionURL != nil {
			session = stripeCheckoutSession{ID: *sessionID, URL: *sessionURL}
			return nil
		}
		// The album lock fences payment and deletion while the time-bounded provider call creates a session.
		session, err = client.createSession(ctx, payment, cents, bytes, days, successURL, cancelURL)
		if err != nil {
			return err
		}
		result, err := tx.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id=$2,checkout_url=$3,updated_at=now()
			WHERE id=$1 AND status='pending' AND (provider_session_id IS NULL OR provider_session_id=$2)`, payment, session.ID, session.URL)
		if err != nil {
			return err
		}
		if result.RowsAffected() != 1 {
			return errors.New("checkout state changed while creating session")
		}
		return nil
	})
	return session, err
}

func (c stripeCheckoutClient) createSession(ctx context.Context, payment string, cents int, bytes int64, days int, successURL, cancelURL string) (stripeCheckoutSession, error) {
	var session stripeCheckoutSession
	if !strings.HasPrefix(c.key, "sk_test_") || payment == "" || cents <= 0 || bytes <= 0 || (days != 90 && days != 365) {
		return session, errors.New("invalid test checkout configuration")
	}
	form := url.Values{
		"mode": {"payment"}, "success_url": {successURL}, "cancel_url": {cancelURL},
		"client_reference_id": {payment}, "metadata[payment_id]": {payment}, "payment_intent_data[metadata][payment_id]": {payment},
		"line_items[0][price_data][currency]":           {"eur"},
		"line_items[0][price_data][unit_amount]":        {strconv.Itoa(cents)},
		"line_items[0][price_data][tax_behavior]":       {"inclusive"},
		"line_items[0][price_data][product_data][name]": {fmt.Sprintf("Pixshar album: %d GB, %d days", bytes/1_000_000_000, days)},
		"line_items[0][quantity]":                       {"1"},
		"billing_address_collection":                    {"required"}, "customer_creation": {"always"},
	}
	if c.automaticTax {
		form.Set("automatic_tax[enabled]", "true")
	}
	if c.invoiceCreation {
		form.Set("invoice_creation[enabled]", "true")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if err != nil {
		return session, err
	}
	req.SetBasicAuth(c.key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", "pixshar-checkout-"+payment)
	client := c.http
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return session, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var details struct {
			Error struct {
				Type string `json:"type"`
				Code string `json:"code"`
			} `json:"error"`
		}
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&details); err != nil {
			return session, &stripeRequestError{status: resp.StatusCode}
		}
		return session, &stripeRequestError{status: resp.StatusCode, kind: stripeErrorToken(details.Error.Type), code: stripeErrorToken(details.Error.Code)}
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&session); err != nil {
		return session, err
	}
	u, err := url.Parse(session.URL)
	if session.ID == "" || err != nil || u.Scheme != "https" || u.Host != "checkout.stripe.com" || u.User != nil {
		return stripeCheckoutSession{}, errors.New("stripe returned an invalid checkout session")
	}
	return session, nil
}
