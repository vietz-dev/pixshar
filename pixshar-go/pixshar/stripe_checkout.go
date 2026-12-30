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
)

type stripeCheckoutClient struct {
	endpoint string
	key      string
	http     *http.Client
}

type stripeCheckoutSession struct {
	ID  string `json:"id"`
	URL string `json:"url"`
}

func (a *App) createCheckoutSession(ctx context.Context, client stripeCheckoutClient, payment, successURL, cancelURL string) (stripeCheckoutSession, error) {
	if !strings.HasPrefix(client.key, "sk_test_") {
		return stripeCheckoutSession{}, errors.New("Stripe checkout requires a test key")
	}
	var cents, days int
	var bytes int64
	var sessionID, sessionURL *string
	err := a.DB.QueryRow(ctx, `SELECT p.gross_cents,a.original_bytes,a.term_days,p.provider_session_id,p.checkout_url
		FROM pixshar_checkout_payment p JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		WHERE p.id=$1 AND p.status='pending' AND a.paid_at IS NULL`, payment).Scan(&cents, &bytes, &days, &sessionID, &sessionURL)
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	if sessionID != nil && sessionURL != nil {
		return stripeCheckoutSession{ID: *sessionID, URL: *sessionURL}, nil
	}
	session, err := client.createSession(ctx, payment, cents, bytes, days, successURL, cancelURL)
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	result, err := a.DB.Exec(ctx, `UPDATE pixshar_checkout_payment SET provider_session_id=$2,checkout_url=$3,updated_at=now()
		WHERE id=$1 AND status='pending' AND (provider_session_id IS NULL OR provider_session_id=$2)`, payment, session.ID, session.URL)
	if err != nil {
		return stripeCheckoutSession{}, err
	}
	if result.RowsAffected() != 1 {
		return stripeCheckoutSession{}, errors.New("checkout state changed while creating session")
	}
	return session, nil
}

func (c stripeCheckoutClient) createSession(ctx context.Context, payment string, cents int, bytes int64, days int, successURL, cancelURL string) (stripeCheckoutSession, error) {
	var session stripeCheckoutSession
	if !strings.HasPrefix(c.key, "sk_test_") || payment == "" || cents <= 0 || bytes <= 0 || (days != 90 && days != 365) {
		return session, errors.New("invalid test checkout configuration")
	}
	form := url.Values{
		"mode": {"payment"}, "success_url": {successURL}, "cancel_url": {cancelURL},
		"client_reference_id": {payment}, "metadata[payment_id]": {payment},
		"line_items[0][price_data][currency]":           {"eur"},
		"line_items[0][price_data][unit_amount]":        {strconv.Itoa(cents)},
		"line_items[0][price_data][tax_behavior]":       {"inclusive"},
		"line_items[0][price_data][product_data][name]": {fmt.Sprintf("Pixshar album: %d GB, %d days", bytes/1_000_000_000, days)},
		"line_items[0][quantity]":                       {"1"},
		"automatic_tax[enabled]":                        {"true"}, "invoice_creation[enabled]": {"true"},
		"billing_address_collection": {"required"}, "customer_creation": {"always"},
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint+"/v1/checkout/sessions", strings.NewReader(form.Encode()))
	if err != nil {
		return session, err
	}
	req.SetBasicAuth(c.key, "")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Idempotency-Key", "pixshar-checkout-"+payment)
	resp, err := c.http.Do(req)
	if err != nil {
		return session, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return session, fmt.Errorf("stripe checkout returned HTTP %d", resp.StatusCode)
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
