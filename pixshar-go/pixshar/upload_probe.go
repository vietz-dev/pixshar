package pixshar

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *App) probeGuestUploads(ctx context.Context) error {
	// Expired grants still protect staging for photos awaiting recovery.
	if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_guest_upload WHERE (photo_id,guest,attempt) IN (
		SELECT g.photo_id,g.guest,g.attempt FROM pixshar_guest_upload g JOIN photo p ON p.id=g.photo_id
		WHERE COALESCE(g.put_expires_at,g.expires_at+interval '30 seconds')+interval '1 minute'<=now()
		AND (p.status<>'PENDING' OR p.native_ready_at IS NOT NULL)
		ORDER BY g.expires_at LIMIT 100 FOR UPDATE OF g SKIP LOCKED)`); err != nil {
		return err
	}
	var event, photo, guest, key string
	var lease, observedAt, expiresAt time.Time
	var putExpiry *time.Time
	var photographer *string
	err := a.DB.QueryRow(ctx, `WITH next AS (
		SELECT g.photo_id,g.guest,g.attempt,p."eventId"
		FROM pixshar_guest_upload g JOIN photo p ON p.id=g.photo_id
		WHERE g.probe_at<=now() AND p.status='PENDING' AND p.native_ready_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM pixshar_album_purchase a WHERE a.event_id=p."eventId" AND a.payment_hold_reason IS NOT NULL)
		ORDER BY g.probe_at,g.photo_id,g.guest LIMIT 1 FOR UPDATE OF g SKIP LOCKED
		) UPDATE pixshar_guest_upload g SET probe_at=clock_timestamp()+interval '2 minutes'
		FROM next WHERE g.photo_id=next.photo_id AND g.guest=next.guest AND g.attempt=next.attempt
		RETURNING next."eventId",next.photo_id,next.guest,g.object_key,g.probe_at,
			statement_timestamp()::timestamp,g.expires_at,g.put_expires_at,g.photographer_name`).
		Scan(&event, &photo, &guest, &key, &lease, &observedAt, &expiresAt, &putExpiry, &photographer)
	if err != nil {
		return err
	}
	p, err := readUploadPhoto(ctx, a.DB, event, photo, false)
	if err != nil || p.Status != "PENDING" || p.Ready {
		return err
	}
	candidate, checkErr := completionForKey(event, guest, p, key)
	candidate.Photographer = photographer
	if checkErr == nil {
		checkErr = a.verifyUpload(ctx, candidate, true)
	}

	// Settle a timed-out S3 read while the probe lease still fences other workers.
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var rejected uploadProblem
	terminal := errors.As(checkErr, &rejected)
	err = pgx.BeginFunc(finish, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForUpload(finish, tx, event); err != nil {
			if errors.Is(err, errAlbumInactive) || errors.Is(err, errPaymentHold) || errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			return err
		}
		current, err := readUploadPhoto(finish, tx, event, photo, true)
		if err != nil || current.Status != "PENDING" || current.Ready {
			return err
		}
		// A negative result describes the observation that started under this
		// lease, even if S3's response arrived after the PUT deadline.
		var freshNegative bool
		var currentPhotographer *string
		err = tx.QueryRow(finish, `
			SELECT COALESCE(put_expires_at,expires_at+interval '30 seconds')+interval '1 minute'<=$5,photographer_name
			FROM pixshar_guest_upload WHERE photo_id=$1 AND guest=$2 AND object_key=$3
			AND probe_at=$4 AND probe_at>clock_timestamp()
			AND expires_at=$6 AND put_expires_at IS NOT DISTINCT FROM $7 FOR UPDATE`,
			photo, guest, key, lease, observedAt, expiresAt, putExpiry).Scan(&freshNegative, &currentPhotographer)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if checkErr == nil {
			target, err := completionForKey(event, guest, current, key)
			target.Photographer = currentPhotographer
			if err == nil && target.matches(candidate) {
				return queueUpload(finish, tx, target, true)
			}
		}
		if terminal && freshNegative && current.Original == p.Original && current.Hash == p.Hash &&
			equalNullable(current.Expected, p.Expected) && equalNullable(current.Staging, p.Staging) {
			_, err = tx.Exec(finish, `DELETE FROM pixshar_guest_upload WHERE photo_id=$1 AND guest=$2 AND object_key=$3`, photo, guest, key)
			return err
		}
		_, err = tx.Exec(finish, `UPDATE pixshar_guest_upload SET probe_at=clock_timestamp()+interval '30 seconds'
			WHERE photo_id=$1 AND guest=$2 AND object_key=$3`, photo, guest, key)
		return err
	})
	if terminal {
		return err
	}
	return errors.Join(checkErr, err)
}
