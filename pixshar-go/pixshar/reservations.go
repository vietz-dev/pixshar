package pixshar

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

var (
	errAlbumInactive       = errors.New("album is not active")
	errAlbumQuotaFull      = errors.New("album capacity is full")
	errAlbumStagingFull    = errors.New("album staging capacity is full")
	errReservationMismatch = errors.New("upload reservation does not match")
	errInventoryBlocked    = errors.New("album inventory needs reconciliation")
	errPaymentHold         = errors.New("album uploads are on payment hold")
)

func albumGrantLifetime(ctx context.Context, db rowQueryer, event string, maximum time.Duration) (time.Duration, *time.Time, error) {
	var required bool
	var paidAt, expiry *time.Time
	var databaseNow time.Time
	err := db.QueryRow(ctx, `SELECT e.native_entitlement_required,p.paid_at,p.expires_at,clock_timestamp()
		FROM event e LEFT JOIN pixshar_album_purchase p ON p.event_id=e.id WHERE e.id=$1`, event).
		Scan(&required, &paidAt, &expiry, &databaseNow)
	if err != nil {
		return 0, nil, err
	}
	if !required {
		return maximum, nil, nil
	}
	if paidAt == nil || expiry == nil {
		return 0, nil, errAlbumInactive
	}
	// S3 signs at whole-second precision; account for database and signer clocks.
	remaining := min(expiry.Sub(databaseNow), time.Until(*expiry)) - time.Second
	if remaining < time.Second {
		return 0, nil, errAlbumInactive
	}
	return min(maximum, remaining.Truncate(time.Second)), expiry, nil
}

func checkAlbumGrantDeadline(expiry *time.Time, deadline time.Time) error {
	if expiry != nil && deadline.After(*expiry) {
		return errAlbumInactive
	}
	return nil
}

// The event lock serializes every reservation against deletion and other uploads.
func lockAlbumBudget(ctx context.Context, tx pgx.Tx, event string) (int64, error) {
	budget, err := lockAlbumUpload(ctx, tx, event)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !budget.required) {
		return 0, errAlbumInactive
	}
	return budget.limit, err
}

func reserveOriginal(ctx context.Context, tx pgx.Tx, event, photo string, size int64) error {
	limit, err := lockAlbumBudget(ctx, tx, event)
	if err != nil {
		return err
	}
	return reserveOriginalWithinBudget(ctx, tx, event, photo, size, limit)
}

func reserveOriginalWithinBudget(ctx context.Context, tx pgx.Tx, event, photo string, size, limit int64) error {
	if size <= 0 || size > maxPhotoBytes {
		return errReservationMismatch
	}
	var photoEvent string
	if err := tx.QueryRow(ctx, `SELECT "eventId" FROM photo WHERE id=$1`, photo).Scan(&photoEvent); err != nil {
		return err
	}
	if photoEvent != event {
		return errReservationMismatch
	}
	var existingEvent string
	var existingSize int64
	err := tx.QueryRow(ctx, `SELECT event_id,bytes FROM pixshar_original_reservation WHERE photo_id=$1`, photo).Scan(&existingEvent, &existingSize)
	if err == nil {
		if existingEvent != event || existingSize != size {
			return errReservationMismatch
		}
		return nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var used int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(bytes),0)::bigint FROM pixshar_original_reservation WHERE event_id=$1`, event).Scan(&used); err != nil {
		return err
	}
	if used > limit || size > limit-used {
		return errAlbumQuotaFull
	}
	var usageID string
	if err := tx.QueryRow(ctx, `INSERT INTO pixshar_original_reservation(photo_id,event_id,bytes) VALUES($1,$2,$3) RETURNING usage_id::text`, photo, event, size).Scan(&usageID); err != nil {
		return err
	}
	return recordUsage(ctx, tx, "quota_reserved", usageID, event, size)
}

func reserveStaging(ctx context.Context, tx pgx.Tx, event, photo, key string, size int64, grantUntil time.Time) error {
	limit, err := lockAlbumBudget(ctx, tx, event)
	if err != nil {
		return err
	}
	return reserveStagingWithinBudget(ctx, tx, event, photo, key, size, grantUntil, limit)
}

func reserveStagingWithinBudget(ctx context.Context, tx pgx.Tx, event, photo, key string, size int64, grantUntil time.Time, limit int64) error {
	ext := strings.TrimPrefix(filepath.Ext(key), ".")
	if size <= 0 || size > maxPhotoBytes || ext == "" || (ext != "jpg" && imageTypes["image/"+ext] != ext) || !validStagingKey(event, photo, ext, key) {
		return errReservationMismatch
	}
	var reserved bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_original_reservation WHERE event_id=$1 AND photo_id=$2 AND bytes=$3)`, event, photo, size).Scan(&reserved); err != nil {
		return err
	}
	if !reserved {
		return errReservationMismatch
	}
	var existingEvent, existingPhoto string
	var existingSize int64
	err := tx.QueryRow(ctx, `SELECT event_id,photo_id,bytes FROM pixshar_staging_reservation WHERE object_key=$1`, key).
		Scan(&existingEvent, &existingPhoto, &existingSize)
	if err == nil {
		if existingEvent != event || existingPhoto != photo || existingSize != size {
			return errReservationMismatch
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_staging_reservation SET grant_until=greatest(grant_until,$2) WHERE object_key=$1`, key, grantUntil)
		return err
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	var used int64
	if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(bytes),0)::bigint FROM pixshar_staging_reservation WHERE event_id=$1`, event).Scan(&used); err != nil {
		return err
	}
	if used > limit || size > limit-used {
		return errAlbumStagingFull
	}
	_, err = tx.Exec(ctx, `INSERT INTO pixshar_staging_reservation(object_key,event_id,photo_id,bytes,grant_until) VALUES($1,$2,$3,$4,$5)`, key, event, photo, size, grantUntil)
	return err
}
