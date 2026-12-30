package pixshar

import (
	"context"

	"github.com/jackc/pgx/v5"
)

func createCheckoutPayment(ctx context.Context, tx pgx.Tx, purchase, taxBasis string) (string, error) {
	id := ID()
	var created string
	err := tx.QueryRow(ctx, `INSERT INTO pixshar_checkout_payment(id,purchase_id,currency,gross_cents,tax_basis)
		SELECT $1,id,currency,gross_cents,$3 FROM pixshar_album_purchase WHERE id=$2 AND paid_at IS NULL
		RETURNING id`, id, purchase, taxBasis).Scan(&created)
	return created, err
}
