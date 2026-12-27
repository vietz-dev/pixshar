package pixshar

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var errArchivePrivacyBusy = errors.New("archive privacy operation already in progress")

func (a *App) lockArchivePrivacy(ctx context.Context, event string) (*pgxpool.Conn, func(), error) {
	conn, err := a.DB.Acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	var locked bool
	if err = conn.QueryRow(ctx, `SELECT pg_try_advisory_lock(hashtextextended($1, 68423991))`, event).Scan(&locked); err != nil {
		_ = conn.Hijack().Close(context.Background())
		return nil, nil, err
	}
	if !locked {
		conn.Release()
		return nil, nil, errArchivePrivacyBusy
	}
	return conn, func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := conn.Exec(unlockCtx, `SELECT pg_advisory_unlock(hashtextextended($1, 68423991))`, event); err != nil {
			_ = conn.Hijack().Close(unlockCtx)
			return
		}
		conn.Release()
	}, nil
}

func (a *App) reconcileArchivePrivacy(ctx context.Context, event string) error {
	var pending bool
	if err := a.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_archive_privacy WHERE event_id=$1)`, event).Scan(&pending); err != nil || !pending {
		return err
	}
	conn, release, err := a.lockArchivePrivacy(ctx, event)
	if errors.Is(err, errArchivePrivacyBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer release()
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM event WHERE id=$1)`, event).Scan(&exists); err != nil || !exists {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT id FROM event WHERE id=$1 FOR UPDATE`, event); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT photo_ids FROM pixshar_archive_privacy WHERE event_id=$1`, event)
		if err != nil {
			return err
		}
		groups, err := pgx.CollectRows(rows, pgx.RowTo[[]string])
		if err != nil || len(groups) == 0 {
			return err
		}
		var ids []string
		for _, group := range groups {
			ids = append(ids, group...)
		}
		if err := a.scheduleArchives(ctx, tx, event, true); err != nil {
			return err
		}
		_, removed, err := prepareArchivePrivacy(ctx, tx, event, ids)
		if err != nil {
			return err
		}
		// A later prefix sweep cannot find legacy keys after their rows are cleared.
		for _, key := range removed {
			if strings.HasPrefix(key, event+"/archive/") {
				if err := enqueueCleanup(ctx, tx, key, false, 0); err != nil {
					return err
				}
				continue
			}
			if _, err := a.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &key}); err != nil {
				return err
			}
		}
		_, err = tx.Exec(ctx, `DELETE FROM pixshar_archive_privacy WHERE event_id=$1`, event)
		return err
	})
}

type archivePrivacyPart struct {
	id, key, status               string
	photos, members               int
	containsDeleted, allProcessed bool
}

func prepareArchivePrivacy(ctx context.Context, tx pgx.Tx, event string, deleted []string) (map[string]bool, []string, error) {
	rows, err := tx.Query(ctx, `SELECT p.id,p.key,p.status,p."photoCount",count(e."photoId")::int,
        COALESCE(bool_or(e."photoId"=ANY($2)),false),
        COALESCE(bool_and(COALESCE(photo.status='PROCESSED' AND photo."eventId"=$1,false)),false)
        FROM download_archive_part p JOIN download_job j ON j.id=p."jobId"
        LEFT JOIN download_archive_part_entry e ON e."partId"=p.id
        LEFT JOIN photo ON photo.id=e."photoId"
        WHERE j."eventId"=$1 GROUP BY p.id`, event, deleted)
	if err != nil {
		return nil, nil, err
	}
	parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (archivePrivacyPart, error) {
		var p archivePrivacyPart
		err := row.Scan(&p.id, &p.key, &p.status, &p.photos, &p.members, &p.containsDeleted, &p.allProcessed)
		return p, err
	})
	if err != nil {
		return nil, nil, err
	}
	keep := make(map[string]bool)
	var remove, stale []string
	for _, part := range parts {
		if part.key != "" && !validObjectKey(event, part.key) {
			return nil, nil, errors.New("archive key outside event scope")
		}
		if (part.status == "READY" || part.status == "STALE") && part.members > 0 && part.photos == part.members && part.allProcessed && !part.containsDeleted {
			if part.key != "" {
				keep[part.key] = true
			}
			continue
		}
		stale = append(stale, part.id)
		if part.key != "" {
			remove = append(remove, part.key)
		}
	}
	for _, key := range remove {
		if keep[key] {
			return nil, nil, errors.New("archive key shared by conflicting parts")
		}
	}
	if len(stale) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE download_archive_part SET key='',status='STALE',"updatedAt"=now() WHERE id=ANY($1)`, stale); err != nil {
			return nil, nil, err
		}
	}
	return keep, remove, nil
}

func (a *App) purgeArchiveObjects(ctx context.Context, event string, keep map[string]bool, remove []string) error {
	prefix := event + "/archive/"
	if err := a.deletePrefixExcept(ctx, prefix, keep); err != nil {
		return err
	}
	for _, key := range remove {
		if strings.HasPrefix(key, prefix) {
			continue
		}
		if _, err := a.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &key}); err != nil {
			return err
		}
	}
	return nil
}
