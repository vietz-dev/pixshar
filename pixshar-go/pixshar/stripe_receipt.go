package pixshar

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

type stripeReceiptIntent struct {
	ID             string            `json:"id"`
	Object         string            `json:"object"`
	Livemode       bool              `json:"livemode"`
	Status         string            `json:"status"`
	Amount         int               `json:"amount"`
	AmountReceived int               `json:"amount_received"`
	Currency       string            `json:"currency"`
	Metadata       map[string]string `json:"metadata"`
	LatestCharge   stripeCharge      `json:"latest_charge"`
}

func validateStripeReceipt(intent stripeReceiptIntent, payment, reference, currency string, cents int) (string, error) {
	charge := intent.LatestCharge
	if intent.ID != reference || intent.Object != "payment_intent" || intent.Livemode || intent.Status != "succeeded" ||
		intent.Amount != cents || intent.AmountReceived != cents || !strings.EqualFold(intent.Currency, currency) || intent.Metadata["payment_id"] != payment ||
		charge.Object != "charge" || charge.Livemode || !charge.Paid || !strings.HasPrefix(charge.ID, "ch_") || !paymentRefPattern.MatchString(charge.ID) ||
		charge.PaymentIntent != reference || charge.Amount != cents || charge.AmountCaptured != cents || !strings.EqualFold(charge.Currency, currency) ||
		charge.Metadata["payment_id"] != payment {
		return "", errStripePaymentMismatch
	}
	receipt, err := url.Parse(charge.ReceiptURL)
	if err != nil || receipt.Scheme != "https" || receipt.Host != "pay.stripe.com" || receipt.User != nil ||
		!strings.HasPrefix(receipt.Path, "/receipts/") || receipt.Fragment != "" {
		return "", errStripePaymentMismatch
	}
	return receipt.String(), nil
}

func (c stripeCheckoutClient) retrieveReceipt(ctx context.Context, payment, reference, currency string, cents int) (string, error) {
	if !strings.HasPrefix(c.key, "sk_test_") || !strings.HasPrefix(reference, "pi_") || !paymentRefPattern.MatchString(reference) {
		return "", errors.New("invalid test receipt lookup")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	endpoint := c.endpoint + "/v1/payment_intents/" + url.PathEscape(reference) + "?expand%5B%5D=latest_charge"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	req.SetBasicAuth(c.key, "")
	client := c.http
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", errors.New("Stripe receipt lookup failed")
	}
	var intent stripeReceiptIntent
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&intent); err != nil {
		return "", err
	}
	return validateStripeReceipt(intent, payment, reference, currency, cents)
}

func AlbumStripeReceipt(r *web.Request, event string) *web.Response {
	a := From(r)
	if !a.HostedMode || !a.PaidAlbumsEnabled || !a.StripeTestCheckoutEnabled {
		return problem(503, "Receipt is temporarily unavailable")
	}
	if response := throttle(r, "stripe-receipt:"+event, 30); response != nil {
		return response
	}
	var payment, reference, currency string
	var cents int
	err := a.DB.QueryRow(r, `SELECT payment.id,activation.reference,payment.currency,payment.gross_cents
		FROM pixshar_album_purchase purchase
		JOIN pixshar_album_activation activation ON activation.purchase_id=purchase.id AND activation.method='stripe'
		JOIN pixshar_checkout_payment payment ON payment.purchase_id=purchase.id AND payment.provider_payment_id=activation.reference
		WHERE purchase.event_id=$1 AND purchase.paid_at IS NOT NULL AND purchase.paid_at=activation.activated_at`, event).
		Scan(&payment, &reference, &currency, &cents)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Receipt not found")
	}
	if err != nil {
		return failure(err)
	}
	receipt, err := a.stripeCheckout.retrieveReceipt(r, payment, reference, currency, cents)
	if err != nil {
		return problem(503, "Receipt is temporarily unavailable")
	}
	return jsonResponse(Object{"url": receipt})
}
