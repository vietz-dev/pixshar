package pixshar

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

func (a *App) probeGuestUploads(ctx context.Context) error {
	// Expired authorizations are bounded independently of deferred S3 cleanup.
	if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_guest_upload WHERE (photo_id,guest) IN (
		SELECT photo_id,guest FROM pixshar_guest_upload WHERE expires_at<=now()
		ORDER BY expires_at LIMIT 100 FOR UPDATE SKIP LOCKED)`); err != nil {
		return err
	}
	var event, photo, guest string
	err := a.DB.QueryRow(ctx, `WITH next AS (
		SELECT g.photo_id,g.guest,p."eventId"
		FROM pixshar_guest_upload g JOIN photo p ON p.id=g.photo_id
		WHERE g.probe_at<=now() AND g.expires_at>now() AND p.status='PENDING' AND p.native_ready_at IS NULL
		ORDER BY g.probe_at,g.photo_id,g.guest LIMIT 1 FOR UPDATE OF g SKIP LOCKED
		) UPDATE pixshar_guest_upload g SET probe_at=now()+interval '30 seconds'
		FROM next WHERE g.photo_id=next.photo_id AND g.guest=next.guest
		RETURNING next."eventId",next.photo_id,next.guest`).Scan(&event, &photo, &guest)
	if err != nil {
		return err
	}
	p, err := a.completion(ctx, a.DB, event, photo, guest, false)
	if err != nil || p.Status != "PENDING" || p.Ready {
		return err
	}
	if err := a.verifyUpload(ctx, p, true); err != nil {
		var rejected uploadProblem
		if errors.As(err, &rejected) {
			return nil
		}
		return err
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		current, err := a.completion(ctx, tx, event, photo, guest, true)
		if err != nil {
			return err
		}
		if current.Status != "PENDING" || current.Ready || !current.matches(p) {
			return nil
		}
		return queueUpload(ctx, tx, current, true)
	})
}
