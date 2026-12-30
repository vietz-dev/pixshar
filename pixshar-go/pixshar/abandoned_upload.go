package pixshar

import (
	"context"
	"errors"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func (a *App) releaseAbandonedReservation(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var event string
		err := tx.QueryRow(ctx, `SELECT e.id FROM event e JOIN pixshar_original_reservation r ON r.event_id=e.id
			JOIN photo p ON p.id=r.photo_id WHERE p.status='FAILED' AND p."lastError"=$1 AND r.reconcile_after<=now()
			AND NOT EXISTS (SELECT 1 FROM pixshar_staging_reservation s WHERE s.photo_id=p.id)
			AND NOT EXISTS (SELECT 1 FROM pixshar_guest_upload g WHERE g.photo_id=p.id)
			ORDER BY p."updatedAt",p.id FOR UPDATE OF e SKIP LOCKED LIMIT 1`, incompleteUploadMessage).Scan(&event)
		if err != nil {
			return err
		}
		var photo, original string
		err = tx.QueryRow(ctx, `SELECT p.id,p."originalKey" FROM photo p JOIN pixshar_original_reservation r ON r.photo_id=p.id
			WHERE r.event_id=$1 AND p.status='FAILED' AND p."lastError"=$2 AND r.reconcile_after<=now()
			AND NOT EXISTS (SELECT 1 FROM pixshar_staging_reservation s WHERE s.photo_id=p.id)
			AND NOT EXISTS (SELECT 1 FROM pixshar_guest_upload g WHERE g.photo_id=p.id)
			ORDER BY p."updatedAt",p.id FOR UPDATE OF p SKIP LOCKED LIMIT 1`, event, incompleteUploadMessage).Scan(&photo, &original)
		if err != nil {
			return err
		}
		if !validPhotoObjectKey(event, photo, original) {
			return errors.New("abandoned original outside event scope")
		}
		_, err = a.S3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &a.Bucket, Key: &original})
		if err == nil {
			_, err = tx.Exec(ctx, `UPDATE pixshar_original_reservation SET reconcile_after=now()+interval '1 hour' WHERE photo_id=$1`, photo)
			return err
		}
		if !isMissingObject(err) {
			return err
		}
		// A missing bucket is not evidence that an individual original was deleted.
		if _, err := a.S3.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: &a.Bucket}); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM pixshar_original_reservation WHERE photo_id=$1`, photo)
		return err
	})
}
