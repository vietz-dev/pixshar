package pixshar

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func TestApprovedAbandonedQuotaReleasesOnlyAfterStorageIsClear(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	data, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	original := originalKey(event, photo, "heic")
	stage := stagingKey(event, photo, "heic", "")
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET "originalKey"=$2 WHERE id=$1`, photo, original); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{original, stage} {
		if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: aws.String(key), Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data)))}); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		for _, key := range []string{original, stage} {
			if _, err := app.S3.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: aws.String(key)}); err != nil {
				t.Error(err)
			}
		}
	})
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		if err := reserveOriginal(ctx, tx, event, photo, int64(len(data))); err != nil {
			return err
		}
		if err := reserveStaging(ctx, tx, event, photo, stage, int64(len(data)), time.Now().Add(time.Hour)); err != nil {
			return err
		}
		if err := enqueueCleanup(ctx, tx, stage, false, 0); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE photo SET status='FAILED',"lastError"=$2 WHERE id=$1`, photo, incompleteUploadMessage)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := app.releaseAbandonedReservation(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("release while staging exists = %v, want no candidate", err)
	}
	// No signed grant was issued for this fixture; advance its recorded deadline to exercise cleanup.
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_staging_reservation SET grant_until=now()-interval '1 minute' WHERE object_key=$1`, stage); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='1900-01-01' WHERE key=$1 AND NOT prefix`, stage); err != nil {
		t.Fatal(err)
	}
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.releaseAbandonedReservation(ctx); err != nil {
		t.Fatal(err)
	}
	var reserved bool
	if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_original_reservation WHERE photo_id=$1)`, photo).Scan(&reserved); err != nil || !reserved {
		t.Fatalf("reservation with an existing original = %v, %v; want retained", reserved, err)
	}
	if _, err := app.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: &original}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_original_reservation SET reconcile_after=now()-interval '1 minute' WHERE photo_id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if err := app.releaseAbandonedReservation(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_original_reservation WHERE photo_id=$1)`, photo).Scan(&reserved); err != nil || reserved {
		t.Fatalf("reservation after storage cleanup = %v, %v; want released", reserved, err)
	}
}
