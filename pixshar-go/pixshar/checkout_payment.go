package pixshar

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func createCheckoutPayment(ctx context.Context, tx pgx.Tx, purchase, taxBasis string) (string, error) {
	var event *string
	if err := tx.QueryRow(ctx, `SELECT event_id FROM pixshar_album_purchase WHERE id=$1`, purchase).Scan(&event); err != nil {
		return "", err
	}
	if event == nil {
		return "", pgx.ErrNoRows
	}
	var buyer, email string
	if err := tx.QueryRow(ctx, `SELECT e."createdById",u.email FROM event e JOIN "user" u ON u.id=e."createdById"
		WHERE e.id=$1 AND e.native_entitlement_required FOR UPDATE OF e`, *event).Scan(&buyer, &email); err != nil {
		return "", err
	}
	var paid bool
	if err := tx.QueryRow(ctx, `SELECT paid_at IS NOT NULL FROM pixshar_album_purchase WHERE id=$1 AND event_id=$2 FOR UPDATE`, purchase, *event).Scan(&paid); err != nil {
		return "", err
	}
	if paid {
		return "", errActivationConflict
	}
	var existing string
	var existingBuyer, existingEmail *string
	err := tx.QueryRow(ctx, `SELECT id,buyer_user_id,buyer_email FROM pixshar_checkout_payment
		WHERE purchase_id=$1 AND status='pending' FOR UPDATE`, purchase).Scan(&existing, &existingBuyer, &existingEmail)
	if err == nil {
		if existingBuyer == nil || existingEmail == nil || *existingBuyer != buyer || *existingEmail == "" {
			return "", errCheckoutUnavailable
		}
		return existing, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	id := ID()
	var created string
	err = tx.QueryRow(ctx, `INSERT INTO pixshar_checkout_payment(id,purchase_id,currency,gross_cents,tax_basis,buyer_user_id,buyer_email)
		SELECT $1,id,currency,gross_cents,$3,$4,$5 FROM pixshar_album_purchase WHERE id=$2 AND paid_at IS NULL
		RETURNING id`, id, purchase, taxBasis, buyer, email).Scan(&created)
	if err != nil {
		return "", err
	}
	if err := recordUsage(ctx, tx, "order", created, *event, 1); err != nil {
		return "", err
	}
	return created, nil
}
