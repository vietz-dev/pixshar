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
)

type stripeDispute struct {
	ID            string `json:"id"`
	Object        string `json:"object"`
	Livemode      bool   `json:"livemode"`
	Charge        string `json:"charge"`
	PaymentIntent string `json:"payment_intent"`
	Currency      string `json:"currency"`
	Amount        int    `json:"amount"`
	Status        string `json:"status"`
}

func validStripeChargeID(id string) bool {
	return (strings.HasPrefix(id, "ch_") || strings.HasPrefix(id, "py_")) && paymentRefPattern.MatchString(id)
}

func (c stripeCheckoutClient) retrieveCharge(ctx context.Context, id string) (stripeCharge, error) {
	var charge stripeCharge
	if !strings.HasPrefix(c.key, "sk_test_") || !validStripeChargeID(id) {
		return charge, errors.New("invalid test charge lookup")
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint+"/v1/charges/"+url.PathEscape(id), nil)
	if err != nil {
		return charge, err
	}
	req.SetBasicAuth(c.key, "")
	client := c.http
	if client == nil {
		client = http.DefaultClient
	}
	response, err := client.Do(req)
	if err != nil {
		return charge, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return charge, fmt.Errorf("Stripe charge lookup returned HTTP %d", response.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&charge); err != nil {
		return charge, err
	}
	return charge, nil
}

func (a *App) resolveStripeDispute(ctx context.Context, eventType string, raw json.RawMessage) (stripeAdversePayment, error) {
	var dispute stripeDispute
	if err := json.Unmarshal(raw, &dispute); err != nil {
		return stripeAdversePayment{}, err
	}
	if dispute.Object != "dispute" || dispute.Livemode || !(strings.HasPrefix(dispute.ID, "dp_") || strings.HasPrefix(dispute.ID, "du_")) || !paymentRefPattern.MatchString(dispute.ID) ||
		!validStripeChargeID(dispute.Charge) || dispute.Amount <= 0 ||
		(dispute.PaymentIntent != "" && (!strings.HasPrefix(dispute.PaymentIntent, "pi_") || !paymentRefPattern.MatchString(dispute.PaymentIntent))) {
		return stripeAdversePayment{}, errStripePaymentMismatch
	}
	closed := false
	switch dispute.Status {
	case "needs_response", "under_review", "warning_needs_response", "warning_under_review":
	case "won", "lost", "warning_closed", "prevented":
		closed = true
	default:
		return stripeAdversePayment{}, errStripePaymentMismatch
	}
	if eventType == "charge.dispute.closed" && !closed {
		return stripeAdversePayment{}, errStripePaymentMismatch
	}
	var payment, currency string
	var cents int
	if dispute.PaymentIntent != "" {
		var count int
		var foundPayment, foundCurrency *string
		var foundCents *int
		if err := a.DB.QueryRow(ctx, `SELECT min(id),min(currency),min(gross_cents),count(*) FROM pixshar_checkout_payment
			WHERE provider_payment_id=$1 OR reconcile_paid_intent=$1`, dispute.PaymentIntent).
			Scan(&foundPayment, &foundCurrency, &foundCents, &count); err != nil {
			return stripeAdversePayment{}, err
		}
		if count > 1 {
			return stripeAdversePayment{}, errStripePaymentMismatch
		}
		if count == 1 {
			payment, currency, cents = *foundPayment, *foundCurrency, *foundCents
		}
	}
	intent := dispute.PaymentIntent
	if payment == "" {
		charge, err := a.stripeCheckout.retrieveCharge(ctx, dispute.Charge)
		if err != nil {
			return stripeAdversePayment{}, err
		}
		if charge.ID != dispute.Charge || charge.Object != "charge" || charge.Livemode || !charge.Paid ||
			!strings.HasPrefix(charge.PaymentIntent, "pi_") || !paymentRefPattern.MatchString(charge.PaymentIntent) ||
			charge.Metadata["payment_id"] == "" || charge.Amount <= 0 || charge.AmountCaptured != charge.Amount ||
			(intent != "" && intent != charge.PaymentIntent) {
			return stripeAdversePayment{}, errStripePaymentMismatch
		}
		payment, intent, currency, cents = charge.Metadata["payment_id"], charge.PaymentIntent, charge.Currency, charge.Amount
	}
	if !strings.EqualFold(currency, dispute.Currency) || dispute.Amount > cents {
		return stripeAdversePayment{}, errStripePaymentMismatch
	}
	return stripeAdversePayment{payment: payment, intent: intent, currency: currency, amount: cents, status: "disputed",
		disputeID: dispute.ID, chargeID: dispute.Charge, disputeStatus: dispute.Status, disputeAmount: dispute.Amount, disputeClosed: closed}, nil
}
