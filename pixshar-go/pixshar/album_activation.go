package pixshar

import (
	"context"
	"errors"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

var (
	errActivationForbidden = errors.New("payment attestation requires an administrator")
	errActivationConflict  = errors.New("purchase has another activation")
	errPaymentReference    = errors.New("payment reference has already been used")
	errInvalidPaymentRef   = errors.New("invalid payment reference")
	paymentRefPattern      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{2,119}$`)
)

// The caller must independently verify the payment before recording this attestation.
func attestAlbumPayment(ctx context.Context, tx pgx.Tx, purchase, verifier, reference string) (time.Time, error) {
	if !paymentRefPattern.MatchString(reference) {
		return time.Time{}, errInvalidPaymentRef
	}
	var event *string
	if err := tx.QueryRow(ctx, `SELECT event_id FROM pixshar_album_purchase WHERE id=$1`, purchase).Scan(&event); err != nil {
		return time.Time{}, err
	}
	if event == nil {
		return time.Time{}, pgx.ErrNoRows
	}
	var locked string
	if err := tx.QueryRow(ctx, `SELECT id FROM event WHERE id=$1 AND native_entitlement_required FOR UPDATE`, *event).Scan(&locked); err != nil {
		return time.Time{}, err
	}
	var role string
	var verified bool
	if err := tx.QueryRow(ctx, `SELECT native_role,"emailVerified" FROM "user" WHERE id=$1 FOR SHARE`, verifier).Scan(&role, &verified); err != nil {
		return time.Time{}, err
	}
	if role != "ADMIN" || !verified {
		return time.Time{}, errActivationForbidden
	}
	return activateLockedAlbumPayment(ctx, tx, purchase, *event, "manual", reference, &verifier)
}

func activateLockedAlbumPayment(ctx context.Context, tx pgx.Tx, purchase, event, method, reference string, verifier *string) (time.Time, error) {
	if !paymentRefPattern.MatchString(reference) {
		return time.Time{}, errInvalidPaymentRef
	}
	var paidAt *time.Time
	if err := tx.QueryRow(ctx, `SELECT paid_at FROM pixshar_album_purchase WHERE id=$1 AND event_id=$2 FOR UPDATE`, purchase, event).Scan(&paidAt); err != nil {
		return time.Time{}, err
	}
	var existingMethod, existingReference string
	var activatedAt time.Time
	err := tx.QueryRow(ctx, `SELECT method,reference,activated_at FROM pixshar_album_activation WHERE purchase_id=$1`, purchase).
		Scan(&existingMethod, &existingReference, &activatedAt)
	if err == nil {
		if existingMethod == method && existingReference == reference && paidAt != nil && paidAt.Equal(activatedAt) {
			return activatedAt, nil
		}
		return time.Time{}, errActivationConflict
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return time.Time{}, err
	}
	if paidAt != nil {
		return time.Time{}, errActivationConflict
	}
	if err := tx.QueryRow(ctx, `SELECT clock_timestamp()`).Scan(&activatedAt); err != nil {
		return time.Time{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO pixshar_album_activation(purchase_id,method,reference,verified_by,activated_at)
		VALUES($1,$2,$3,$4,$5)`, purchase, method, reference, verifier, activatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return time.Time{}, errPaymentReference
	}
	if err != nil {
		return time.Time{}, err
	}
	if _, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET paid_at=$2,expires_at=$2::timestamptz+term_days*interval '24 hours' WHERE id=$1`, purchase, activatedAt); err != nil {
		return time.Time{}, err
	}
	_, err = tx.Exec(ctx, `INSERT INTO pixshar_album_reminder(purchase_id,days_before,due_at,next_attempt_at)
		SELECT $1,days,expires_at-days*interval '24 hours',expires_at-days*interval '24 hours'
		FROM pixshar_album_purchase CROSS JOIN unnest(ARRAY[30,7,1]) AS days WHERE id=$1`, purchase)
	if err != nil {
		return time.Time{}, err
	}
	if err := recordUsage(ctx, tx, "activation", purchase, event, 1); err != nil {
		return time.Time{}, err
	}
	return activatedAt, nil
}
