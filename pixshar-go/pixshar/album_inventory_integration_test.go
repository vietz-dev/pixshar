package pixshar

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/jackc/pgx/v5"
)

func TestApprovedInventoryCountsAllStorageAndHoldsDrift(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	app.Bucket = "pixshar-inventory-" + ID()
	if _, err := app.S3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &app.Bucket}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.purgeAllObjectVersions(context.Background(), event+"/"); err != nil {
			t.Error(err)
		}
		if _, err := app.S3.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: &app.Bucket}); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.S3.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: &app.Bucket,
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}}); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	display, err := os.ReadFile("testdata/bell-48mp.jpg")
	if err != nil {
		t.Fatal(err)
	}
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	member, err := writer.Create("bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(original); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	photo := pendingReservationPhoto(t, app, ctx, event)
	originalKey := originalKey(event, photo, "heic")
	displayKey := event + "/" + photo + "/display.jpg"
	stage := stagingKey(event, photo, "heic", "")
	zipKey := event + "/archive/ORIGINAL-part-1.zip"
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET "originalKey"=$2,"displayKey"=$3,native_expected_size=$4 WHERE id=$1`, photo, originalKey, displayKey, len(original)); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		if err := reserveOriginal(ctx, tx, event, photo, int64(len(original))); err != nil {
			return err
		}
		return reserveStaging(ctx, tx, event, photo, stage, int64(len(original)), time.Now().Add(time.Hour))
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET status='PROCESSED' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	objects := []struct {
		key  string
		data []byte
	}{{originalKey, original}, {originalKey, original}, {displayKey, display}, {stage, original}, {zipKey, archive.Bytes()}}
	for _, object := range objects {
		if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: aws.String(object.key), Body: bytes.NewReader(object.data), ContentLength: aws.Int64(int64(len(object.data)))}); err != nil {
			t.Fatal(err)
		}
	}
	multipartKey := event + "/archive/incomplete.zip"
	upload, err := app.S3.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &app.Bucket, Key: &multipartKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.S3.UploadPart(ctx, &s3.UploadPartInput{Bucket: &app.Bucket, Key: &multipartKey, UploadId: upload.UploadId,
		PartNumber: aws.Int32(1), Body: bytes.NewReader(original), ContentLength: aws.Int64(int64(len(original)))}); err != nil {
		t.Fatal(err)
	}
	unrelatedKey := "another-album/archive/incomplete.zip"
	unrelated, err := app.S3.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &app.Bucket, Key: &unrelatedKey})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := app.S3.AbortMultipartUpload(context.Background(), &s3.AbortMultipartUploadInput{Bucket: &app.Bucket, Key: &unrelatedKey, UploadId: unrelated.UploadId}); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.S3.UploadPart(ctx, &s3.UploadPartInput{Bucket: &app.Bucket, Key: &unrelatedKey, UploadId: unrelated.UploadId,
		PartNumber: aws.Int32(1), Body: bytes.NewReader(original), ContentLength: aws.Int64(int64(len(original)))}); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcileAlbumInventory(ctx); err != nil {
		t.Fatal(err)
	}
	var originalBytes, objectBytes, multipartBytes int64
	var drift int
	var blocked bool
	if err := app.DB.QueryRow(ctx, `SELECT inventory_original_bytes,inventory_object_bytes,inventory_multipart_bytes,inventory_drift_count,inventory_blocked
		FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&originalBytes, &objectBytes, &multipartBytes, &drift, &blocked); err != nil {
		t.Fatal(err)
	}
	wantObjects := int64(3*len(original) + len(display) + archive.Len())
	if originalBytes != int64(len(original)) || objectBytes != wantObjects || multipartBytes != int64(len(original)) || drift != 0 || blocked {
		t.Fatalf("inventory originals %d, objects %d, multipart %d, drift %d, blocked %v; want %d, %d, %d, 0, false",
			originalBytes, objectBytes, multipartBytes, drift, blocked, len(original), wantObjects, len(original))
	}
	if _, err := app.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: &originalKey}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcileAlbumInventory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { _, err := lockAlbumBudget(ctx, tx, event); return err }); !errors.Is(err, errInventoryBlocked) {
		t.Fatalf("upload during inventory drift = %v, want a reconciliation hold", err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); err != nil {
		t.Fatalf("export while inventory is held: %v", err)
	}
	if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: &originalKey, Body: bytes.NewReader(original), ContentLength: aws.Int64(int64(len(original)))}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcileAlbumInventory(ctx); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { _, err := lockAlbumBudget(ctx, tx, event); return err }); err != nil {
		t.Fatalf("uploads after inventory recovery: %v", err)
	}
}

func TestApprovedInventoryFailureHoldsUploadsAndRetries(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	bucket := app.Bucket
	app.Bucket = "pixshar-missing-" + ID()
	err := app.reconcileAlbumInventory(ctx)
	app.Bucket = bucket
	if err == nil {
		t.Fatal("inventory succeeded against a missing bucket")
	}
	var blocked, scheduled bool
	if err := app.DB.QueryRow(ctx, `SELECT inventory_blocked,inventory_next_at>now() FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&blocked, &scheduled); err != nil || !blocked || !scheduled {
		t.Fatalf("inventory hold = %v, retry scheduled = %v, error = %v", blocked, scheduled, err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { _, err := lockAlbumBudget(ctx, tx, event); return err }); !errors.Is(err, errInventoryBlocked) {
		t.Fatalf("upload during storage failure = %v, want a reconciliation hold", err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.reconcileAlbumInventory(ctx); err != nil {
		t.Fatalf("inventory retry after storage recovery: %v", err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT inventory_blocked FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&blocked); err != nil || blocked {
		t.Fatalf("inventory hold after recovery = %v, %v", blocked, err)
	}
}
