package pixshar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func TestApprovedInvalidGuestPhotoReleasesQuotaAfterCleanup(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	data, err := os.ReadFile("testdata/bell-48mp.jpg")
	if err != nil {
		t.Fatal(err)
	}
	data = data[:8]
	digest := sha256.Sum256(data)
	file := uploadFile{Name: "damaged.jpg", Ext: "jpg", ContentType: "image/jpeg", Size: int64(len(data)), Hash: hex.EncodeToString(digest[:])}
	guest := strings.Repeat("a", 64)
	var result Object
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		budget, err := lockAlbumUpload(ctx, tx, event)
		if err != nil {
			return err
		}
		result, err = app.initUpload(ctx, tx, event, "GUEST", guest, "", file, budget)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	photo := result["id"].(string)
	var stage string
	if err := app.DB.QueryRow(ctx, `SELECT object_key FROM pixshar_staging_reservation WHERE photo_id=$1`, photo).Scan(&stage); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := app.S3.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: &stage}); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: &stage, Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data))), ContentType: aws.String("image/jpeg")}); err != nil {
		t.Fatal(err)
	}
	candidate, err := app.completion(ctx, app.DB, event, photo, guest, result["uploadToken"].(string), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return queueUpload(ctx, tx, candidate, true) }); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_ready_at='1900-01-01' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if err := app.workPhoto(ctx); !errors.Is(err, invalidImage) {
		t.Fatalf("damaged photo error = %v, want invalid image", err)
	}
	var status string
	var cleanup bool
	if err := app.DB.QueryRow(ctx, `SELECT status,EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$2 AND NOT prefix) FROM photo WHERE id=$1`, photo, stage).Scan(&status, &cleanup); err != nil || status != "FAILED" || !cleanup {
		t.Fatalf("terminal status %q, staging cleanup %v, error %v", status, cleanup, err)
	}
	if count, err := app.retryPhotos(ctx, event); err != nil || count != 0 {
		t.Fatalf("retry of terminal staged photo = %d, error %v; want none", count, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_guest_upload SET put_expires_at=now()-interval '2 minutes' WHERE photo_id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_staging_reservation SET grant_until=now()-interval '1 minute' WHERE photo_id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='1900-01-01' WHERE key=$1 AND NOT prefix`, stage); err != nil {
		t.Fatal(err)
	}
	if err := app.probeGuestUploads(ctx); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		t.Fatal(err)
	}
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.releaseAbandonedReservation(ctx); err != nil {
		t.Fatal(err)
	}
	var reserved bool
	if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_original_reservation WHERE photo_id=$1)`, photo).Scan(&reserved); err != nil || reserved {
		t.Fatalf("invalid photo reservation remains = %v, error %v", reserved, err)
	}
}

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
