package pixshar

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

func PhotoCredit(r *web.Request, id string) *web.Response {
	var input struct {
		photoSelection
		Name string `json:"photographerName"`
	}
	if r.JSONInto(&input) != nil || !input.valid(1000) || textLength(input.Name) > 100 {
		return problem(400, "Invalid photographer or photo selection")
	}
	a := From(r)
	var updated int64
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForMedia(r, tx, id); err != nil {
			return err
		}
		var changed []string
		err := tx.QueryRow(r, `WITH renamed AS (
			UPDATE photo SET "photographerName"=NULLIF($3,''),"updatedAt"=now()
			WHERE "eventId"=$1 AND id=ANY($2) AND "photographerName" IS DISTINCT FROM NULLIF($3,'')
			RETURNING id,status
		) SELECT count(*), ARRAY(SELECT id FROM renamed WHERE status='PROCESSED')
		FROM photo WHERE "eventId"=$1 AND id=ANY($2)`, id, input.IDs, strings.TrimSpace(input.Name)).Scan(&updated, &changed)
		if err != nil || len(changed) == 0 {
			return err
		}
		// Fence old snapshots before reading membership, including parts just published by a worker.
		if err := a.scheduleArchives(r, tx, id, true); err != nil {
			return err
		}
		_, err = tx.Exec(r, `UPDATE download_archive_part p SET status='STALE',"updatedAt"=now()
			FROM download_job j WHERE j.id=p."jobId" AND j."eventId"=$1
			AND p.id IN (SELECT "partId" FROM download_archive_part_entry WHERE "photoId"=ANY($2))`, id, changed)
		return err
	})
	if err != nil {
		return uploadFailure(err)
	}
	return jsonResponse(Object{"success": true, "updated": updated})
}

func DeletePhotos(r *web.Request, id string) *web.Response {
	photo := r.PathValue("photo")
	var input photoSelection
	if photo != "" {
		input.IDs = []string{photo}
	} else if r.JSONInto(&input) != nil || !input.valid(1000) {
		return problem(400, "Invalid photo IDs")
	}
	a := From(r)
	var count int
	var keys []string
	conn, release, err := a.lockArchivePrivacy(r, id)
	if errors.Is(err, errArchivePrivacyBusy) {
		return problem(409, "Archive privacy operation already in progress")
	}
	if err != nil {
		return failure(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	// The committed intent lets archive reads repair a purge that outlives a rollback.
	intent := ID()
	if _, err := conn.Exec(r, `INSERT INTO pixshar_archive_privacy(id,event_id,photo_ids) SELECT $1,id,$3 FROM event WHERE id=$2`, intent, id, input.IDs); err != nil {
		return failure(err)
	}
	err = pgx.BeginFunc(r, conn, func(tx pgx.Tx) error {
		if err := lockAlbumForMedia(r, tx, id); err != nil {
			return err
		}
		rows, err := tx.Query(r, `SELECT id,status,"originalKey","displayKey","thumbKey" FROM photo
            WHERE "eventId"=$1 AND id=ANY($2) FOR UPDATE`, id, input.IDs)
		if err != nil {
			return err
		}
		type deleted struct{ ID, Status, Original, Display, Thumb string }
		removed, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (deleted, error) {
			var p deleted
			err := row.Scan(&p.ID, &p.Status, &p.Original, &p.Display, &p.Thumb)
			return p, err
		})
		if err != nil {
			return err
		}
		count = len(removed)
		var published []string
		for _, p := range removed {
			if p.Status == "PROCESSED" {
				published = append(published, p.ID)
			}
		}
		if len(published) > 0 {
			if err := a.scheduleArchives(r, tx, id, true); err != nil {
				return err
			}
			keep, remove, err := prepareArchivePrivacy(r, tx, id, published)
			if err != nil {
				return err
			}
			// The job locks fence publication while old signed archive URLs are revoked.
			if err := a.purgeArchiveObjects(r, id, keep, remove); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(r, `DELETE FROM photo WHERE "eventId"=$1 AND id=ANY($2)`, id, input.IDs); err != nil {
			return err
		}
		for _, p := range removed {
			queued, err := enqueuePhotoCleanup(r, tx, id, p.ID, p.Original, p.Display, p.Thumb)
			if err != nil {
				return err
			}
			keys = append(keys, queued...)
		}
		if _, err := tx.Exec(r, `DELETE FROM pixshar_archive_privacy WHERE id=$1`, intent); err != nil {
			return err
		}
		if len(published) == 0 {
			return nil
		}
		_, err = tx.Exec(r, `UPDATE event SET "processedPhotoCount"=(SELECT count(*) FROM photo WHERE "eventId"=$1 AND status='PROCESSED') WHERE id=$1`, id)
		return err
	})
	release()
	release = nil
	if err != nil {
		return uploadFailure(err)
	}
	if photo != "" && count == 0 {
		return problem(404, "Photo not found")
	}
	a.removePublished(r, keys)
	if photo != "" {
		return jsonResponse(Object{"success": true})
	}
	return jsonResponse(Object{"success": true, "deleted": count})
}

func enqueuePhotoCleanup(ctx context.Context, tx pgx.Tx, event, photo string, objects ...string) ([]string, error) {
	if err := enqueueCleanup(ctx, tx, event+"/"+photo+"/", true, 16*time.Minute); err != nil {
		return nil, err
	}
	var keys []string
	for _, key := range objects {
		if validPhotoObjectKey(event, photo, key) {
			if err := enqueueCleanup(ctx, tx, key, false, 0); err != nil {
				return nil, err
			}
			keys = append(keys, key)
		}
	}
	return keys, nil
}

// DeleteFailedPhotos selects by status inside the transaction, so a photo someone is
// uploading again is never taken with the failed ones the owner saw.
func DeleteFailedPhotos(r *web.Request, id string) *web.Response {
	a := From(r)
	var count int
	var keys []string
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForMedia(r, tx, id); err != nil {
			return err
		}
		rows, err := tx.Query(r, `DELETE FROM photo WHERE "eventId"=$1 AND status='FAILED' RETURNING id,"originalKey","displayKey","thumbKey"`, id)
		if err != nil {
			return err
		}
		type deleted struct{ ID, Original, Display, Thumb string }
		removed, err := pgx.CollectRows(rows, pgx.RowToStructByPos[deleted])
		if err != nil {
			return err
		}
		count = len(removed)
		for _, p := range removed {
			queued, err := enqueuePhotoCleanup(r, tx, id, p.ID, p.Original, p.Display, p.Thumb)
			if err != nil {
				return err
			}
			keys = append(keys, queued...)
		}
		return nil
	})
	if err != nil {
		return uploadFailure(err)
	}
	a.removePublished(r, keys)
	return jsonResponse(Object{"success": true, "deleted": count})
}

func RetryPhotos(r *web.Request, id string) *web.Response {
	count, err := From(r).retryPhotos(r, id)
	if err != nil {
		return uploadFailure(err)
	}
	return jsonResponse(Object{"success": true, "requeued": count})
}

const retryableFailedPhoto = `status='FAILED' AND native_upload_key IS NULL
    AND (NOT (SELECT native_entitlement_required FROM event WHERE id=$1)
        OR EXISTS (SELECT 1 FROM pixshar_original_reservation r WHERE r.photo_id=photo.id))`

func (a *App) retryPhotos(ctx context.Context, id string) (int64, error) {
	var count int64
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForUpload(ctx, tx, id); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE photo SET status='PENDING',native_ready_at=now(),native_claim=NULL,
			native_lease_until=NULL,attempts=0,"lastError"=NULL WHERE "eventId"=$1 AND `+retryableFailedPhoto, id)
		count = tag.RowsAffected()
		return err
	})
	return count, err
}
