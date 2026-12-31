package pixshar

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/jackc/pgx/v5"
)

func (a *App) purgeExpiredAlbum(ctx context.Context) error {
	var operationErr error
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var event, purchase string
		var started *time.Time
		var gracePassed bool
		err := tx.QueryRow(ctx, `SELECT e.id,p.id,p.purge_started_at,
			COALESCE(p.purge_started_at+interval '1 hour'<=clock_timestamp(),false)
			FROM event e JOIN pixshar_album_purchase p ON p.event_id=e.id
			WHERE e.native_entitlement_required AND p.paid_at IS NOT NULL AND p.expires_at<=clock_timestamp()
			AND p.purge_completed_at IS NULL AND (p.purge_next_at IS NULL OR p.purge_next_at<=clock_timestamp())
			ORDER BY p.expires_at,p.id FOR UPDATE OF e SKIP LOCKED LIMIT 1`).Scan(&event, &purchase, &started, &gracePassed)
		if err != nil {
			return err
		}
		deferFailure := func(cause error) error {
			operationErr = cause
			_, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_next_at=clock_timestamp()+interval '15 minutes' WHERE id=$1`, purchase)
			return err
		}
		if !validPhotoObjectKey(event, "scope", event+"/scope/check") {
			return deferFailure(errors.New("invalid expired album object scope"))
		}
		prefix := event + "/"
		if started == nil {
			if err := validatePurgeKeys(ctx, tx, event); err != nil {
				return deferFailure(err)
			}
			if _, err := tx.Exec(ctx, `DELETE FROM download_job WHERE "eventId"=$1`, event); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM photo WHERE "eventId"=$1`, event); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `DELETE FROM pixshar_archive_privacy WHERE event_id=$1`, event); err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `UPDATE event SET "processedPhotoCount"=0 WHERE id=$1`, event); err != nil {
				return err
			}
			if err := enqueueCleanup(ctx, tx, prefix, true, 16*time.Minute); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_started_at=clock_timestamp(),
				purge_next_at=clock_timestamp()+interval '16 minutes' WHERE id=$1`, purchase)
			if err != nil {
				return err
			}
			return recordUsage(ctx, tx, "expiry", purchase, event, 1)
		}
		if err := a.sweepAlbumStorage(ctx, tx, purchase, event, gracePassed); err != nil {
			return deferFailure(err)
		}
		return nil
	})
	return errors.Join(err, operationErr)
}

func (a *App) purgeDeletedAlbum(ctx context.Context) error {
	var operationErr error
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var purchase, prefix string
		var gracePassed bool
		err := tx.QueryRow(ctx, `SELECT id,deleted_album_prefix,
			COALESCE(purge_started_at+interval '1 hour'<=clock_timestamp(),false)
			FROM pixshar_album_purchase WHERE event_id IS NULL AND deleted_album_prefix IS NOT NULL
			AND purge_completed_at IS NULL AND purge_next_at<=clock_timestamp()
			ORDER BY purge_next_at,id FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&purchase, &prefix, &gracePassed)
		if err != nil {
			return err
		}
		event := strings.TrimSuffix(prefix, "/")
		if prefix != event+"/" || !validPhotoObjectKey(event, "scope", event+"/scope/check") {
			operationErr = errors.New("invalid deleted album object scope")
		} else {
			operationErr = a.sweepAlbumStorage(ctx, tx, purchase, event, gracePassed)
		}
		if operationErr != nil {
			_, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_next_at=clock_timestamp()+interval '15 minutes' WHERE id=$1`, purchase)
			return err
		}
		return nil
	})
	return errors.Join(err, operationErr)
}

func (a *App) sweepAlbumStorage(ctx context.Context, tx pgx.Tx, purchase, event string, gracePassed bool) error {
	prefix := event + "/"
	if err := a.purgeAllObjectVersions(ctx, prefix); err != nil {
		return err
	}
	empty, err := a.albumStorageEmpty(ctx, prefix)
	if err != nil {
		return err
	}
	var outstanding bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE left(key,length($1))=$1)
		OR EXISTS(SELECT 1 FROM pixshar_staging_reservation WHERE event_id=$2)`, prefix, event).Scan(&outstanding); err != nil {
		return err
	}
	if empty && !outstanding && gracePassed {
		_, err = tx.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_completed_at=clock_timestamp(),purge_next_at=NULL,
			inventory_checked_at=clock_timestamp(),inventory_original_bytes=0,inventory_object_bytes=0,
			inventory_multipart_bytes=0,inventory_drift_count=0,inventory_blocked=false WHERE id=$1`, purchase)
		return err
	}
	if !empty {
		if err := enqueueCleanup(ctx, tx, prefix, true, 0); err != nil {
			return err
		}
	}
	_, err = tx.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_next_at=clock_timestamp()+interval '15 minutes' WHERE id=$1`, purchase)
	return err
}

func validatePurgeKeys(ctx context.Context, tx pgx.Tx, event string) error {
	rows, err := tx.Query(ctx, `SELECT id,"originalKey","displayKey","thumbKey" FROM photo WHERE "eventId"=$1`, event)
	if err != nil {
		return err
	}
	for rows.Next() {
		var photo, original, display, thumb string
		if err := rows.Scan(&photo, &original, &display, &thumb); err != nil {
			rows.Close()
			return err
		}
		for _, key := range []string{original, display, thumb} {
			if key != "" && !validPhotoObjectKey(event, photo, key) {
				rows.Close()
				return errors.New("expired album has a photo key outside its scope")
			}
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT p.key FROM download_archive_part p JOIN download_job j ON j.id=p."jobId" WHERE j."eventId"=$1`, event)
	if err != nil {
		return err
	}
	for rows.Next() {
		var key string
		if err := rows.Scan(&key); err != nil {
			rows.Close()
			return err
		}
		if key != "" && !validObjectKey(event, key) {
			rows.Close()
			return errors.New("expired album has an archive key outside its scope")
		}
	}
	err = rows.Err()
	rows.Close()
	return err
}

func (a *App) purgeAllObjectVersions(ctx context.Context, prefix string) error {
	versions := s3.NewListObjectVersionsPaginator(a.S3, &s3.ListObjectVersionsInput{Bucket: &a.Bucket, Prefix: &prefix})
	for versions.HasMorePages() {
		page, err := versions.NextPage(ctx)
		if err != nil {
			return err
		}
		objects := make([]types.ObjectIdentifier, 0, len(page.Versions)+len(page.DeleteMarkers))
		for _, version := range page.Versions {
			if version.Key == nil || version.VersionId == nil || !strings.HasPrefix(*version.Key, prefix) {
				return errors.New("storage returned an invalid object version")
			}
			objects = append(objects, types.ObjectIdentifier{Key: version.Key, VersionId: version.VersionId})
		}
		for _, marker := range page.DeleteMarkers {
			if marker.Key == nil || marker.VersionId == nil || !strings.HasPrefix(*marker.Key, prefix) {
				return errors.New("storage returned an invalid delete marker")
			}
			objects = append(objects, types.ObjectIdentifier{Key: marker.Key, VersionId: marker.VersionId})
		}
		if len(objects) == 0 {
			continue
		}
		deleted, err := a.S3.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &a.Bucket, Delete: &types.Delete{Objects: objects}})
		if err != nil {
			return err
		}
		if len(deleted.Errors) != 0 {
			return errors.New("storage returned individual version deletion errors")
		}
	}
	// Silo omits matching multipart uploads when Prefix is set; filter the full listing instead.
	uploads := s3.NewListMultipartUploadsPaginator(a.S3, &s3.ListMultipartUploadsInput{Bucket: &a.Bucket})
	for uploads.HasMorePages() {
		page, err := uploads.NextPage(ctx)
		if err != nil {
			return err
		}
		for _, upload := range page.Uploads {
			if upload.Key == nil || upload.UploadId == nil {
				return errors.New("storage returned an invalid multipart upload")
			}
			if !strings.HasPrefix(*upload.Key, prefix) {
				continue
			}
			_, err := a.S3.AbortMultipartUpload(ctx, &s3.AbortMultipartUploadInput{Bucket: &a.Bucket, Key: upload.Key, UploadId: upload.UploadId})
			var api smithy.APIError
			if err != nil && !(errors.As(err, &api) && api.ErrorCode() == "NoSuchUpload") {
				return err
			}
		}
	}
	return nil
}

func (a *App) albumStorageEmpty(ctx context.Context, prefix string) (bool, error) {
	versions, err := a.S3.ListObjectVersions(ctx, &s3.ListObjectVersionsInput{Bucket: &a.Bucket, Prefix: &prefix, MaxKeys: aws.Int32(1)})
	if err != nil {
		return false, err
	}
	if len(versions.Versions) != 0 || len(versions.DeleteMarkers) != 0 {
		return false, nil
	}
	uploads := s3.NewListMultipartUploadsPaginator(a.S3, &s3.ListMultipartUploadsInput{Bucket: &a.Bucket})
	for uploads.HasMorePages() {
		page, err := uploads.NextPage(ctx)
		if err != nil {
			return false, err
		}
		for _, upload := range page.Uploads {
			if upload.Key == nil || upload.UploadId == nil {
				return false, errors.New("storage returned an invalid multipart upload")
			}
			if strings.HasPrefix(*upload.Key, prefix) {
				return false, nil
			}
		}
	}
	return true, nil
}
