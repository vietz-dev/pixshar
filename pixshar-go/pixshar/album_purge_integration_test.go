package pixshar

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/jackc/pgx/v5"
)

func TestApprovedExpiredAlbumPurgesVersionsAndFencesWorkers(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	app.Bucket = "pixshar-purge-" + ID()
	if _, err := app.S3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &app.Bucket}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, prefix := range []string{event + "/", "another-album/"} {
			if err := app.purgeAllObjectVersions(context.Background(), prefix); err != nil {
				t.Error(err)
			}
		}
		if _, err := app.S3.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: &app.Bucket}); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.S3.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: &app.Bucket,
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	photo := pendingReservationPhoto(t, app, ctx, event)
	original := originalKey(event, photo, "heic")
	archive := event + "/archive/ORIGINAL-part-1.zip"
	other := "another-album/photo/original.heic"
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET "originalKey"=$2,status='PROCESSING',native_claim=$3,
		native_lease_until=now()+interval '2 minutes' WHERE id=$1`, photo, original, ID()); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return app.scheduleArchives(ctx, tx, event, false) }); err != nil {
		t.Fatal(err)
	}
	job := archiveJob{Event: event, Token: ID()}
	if err := app.DB.QueryRow(ctx, `UPDATE download_job SET status='BUILDING',native_claim=$2,native_lease_until=now()+interval '2 minutes'
		WHERE "eventId"=$1 AND quality='ORIGINAL' RETURNING id,native_revision`, event, job.Token).Scan(&job.ID, &job.Revision); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `INSERT INTO download_archive_part(id,"jobId","partIndex",key,"updatedAt") VALUES($1,$2,1,$3,now())`, ID(), job.ID, archive); err != nil {
		t.Fatal(err)
	}
	var zipped bytes.Buffer
	writer := zip.NewWriter(&zipped)
	member, err := writer.Create("bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := member.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for _, object := range []struct {
		key  string
		data []byte
	}{{original, data}, {original, data}, {archive, zipped.Bytes()}, {other, data}} {
		if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: aws.String(object.key), Body: bytes.NewReader(object.data), ContentLength: aws.Int64(int64(len(object.data)))}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: &original}); err != nil {
		t.Fatal(err)
	}
	multipartKey := event + "/archive/incomplete.zip"
	multipart, err := app.S3.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &app.Bucket, Key: &multipartKey})
	if err != nil {
		t.Fatal(err)
	}
	otherMultipartKey := "another-album/archive/incomplete.zip"
	otherMultipart, err := app.S3.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &app.Bucket, Key: &otherMultipartKey})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `WITH target AS (SELECT clock_timestamp()-interval '2 hours' AS expiry)
		UPDATE pixshar_album_purchase SET paid_at=target.expiry-interval '2160 hours',expires_at=target.expiry FROM target WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); err != nil {
		t.Fatal(err)
	}
	var photos, jobs int
	if err := app.DB.QueryRow(ctx, `SELECT (SELECT count(*) FROM photo WHERE "eventId"=$1),
		(SELECT count(*) FROM download_job WHERE "eventId"=$1)`, event).Scan(&photos, &jobs); err != nil || photos != 0 || jobs != 0 {
		t.Fatalf("purge fence left %d photos and %d jobs: %v", photos, jobs, err)
	}
	if active, err := app.renewArchiveLease(ctx, job, true); err != nil || active {
		t.Fatalf("stale archive lease = %v, %v; want rejected", active, err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); !errors.Is(err, errAlbumInactive) {
		t.Fatalf("expired media lock = %v, want inactive", err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='1900-01-01' WHERE key=$1 AND prefix`, event+"/"); err != nil {
		t.Fatal(err)
	}
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); err != nil {
		t.Fatal(err)
	}
	var completed bool
	if err := app.DB.QueryRow(ctx, `SELECT purge_completed_at IS NOT NULL FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&completed); err != nil || completed {
		t.Fatalf("purge completed before the stale-worker grace period = %v, %v", completed, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_started_at=now()-interval '61 minutes',purge_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); err != nil {
		t.Fatal(err)
	}
	empty, err := app.albumStorageEmpty(ctx, event+"/")
	if err != nil || !empty {
		t.Fatalf("expired album versions and uploads empty = %v, %v", empty, err)
	}
	_, err = app.S3.ListParts(ctx, &s3.ListPartsInput{Bucket: &app.Bucket, Key: &multipartKey, UploadId: multipart.UploadId})
	var storageErr smithy.APIError
	if !errors.As(err, &storageErr) || storageErr.ErrorCode() != "NoSuchUpload" {
		t.Fatalf("expired album multipart lookup = %v, want NoSuchUpload", err)
	}
	if _, err := app.S3.ListParts(ctx, &s3.ListPartsInput{Bucket: &app.Bucket, Key: &otherMultipartKey, UploadId: otherMultipart.UploadId}); err != nil {
		t.Fatalf("other album multipart upload was affected: %v", err)
	}
	if size, err := app.objectSize(ctx, other); err != nil || size != int64(len(data)) {
		t.Fatalf("other album object size = %d, %v; want %d", size, err, len(data))
	}
	if err := app.DB.QueryRow(ctx, `SELECT purge_completed_at IS NOT NULL FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&completed); err != nil || !completed {
		t.Fatalf("purge completed = %v, %v", completed, err)
	}
}

func TestApprovedDeletedAlbumRetainsVersionCleanup(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	app.Bucket = "pixshar-delete-" + ID()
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
	data, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	photo := pendingReservationPhoto(t, app, ctx, event)
	key := originalKey(event, photo, "heic")
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET "originalKey"=$2 WHERE id=$1`, photo, key); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: &key, Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data)))}); err != nil {
			t.Fatal(err)
		}
	}
	if err := app.deleteAlbum(ctx, event); err != nil {
		t.Fatal(err)
	}
	var detached bool
	if err := app.DB.QueryRow(ctx, `SELECT event_id IS NULL AND deleted_album_prefix=$1 FROM pixshar_album_purchase WHERE deleted_album_prefix=$1`, event+"/").Scan(&detached); err != nil || !detached {
		t.Fatalf("deleted album retained its cleanup scope = %v, %v", detached, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_started_at=now()-interval '61 minutes',purge_next_at=now()-interval '1 minute' WHERE deleted_album_prefix=$1`, event+"/"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='1900-01-01' WHERE key=$1 AND prefix`, event+"/"); err != nil {
		t.Fatal(err)
	}
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeDeletedAlbum(ctx); err != nil {
		t.Fatal(err)
	}
	empty, err := app.albumStorageEmpty(ctx, event+"/")
	if err != nil || !empty {
		t.Fatalf("deleted album versions empty = %v, %v", empty, err)
	}
	var completed bool
	if err := app.DB.QueryRow(ctx, `SELECT purge_completed_at IS NOT NULL FROM pixshar_album_purchase WHERE deleted_album_prefix=$1`, event+"/").Scan(&completed); err != nil || !completed {
		t.Fatalf("deleted album purge completed = %v, %v", completed, err)
	}
}

func TestApprovedPurgeStorageFailureRemainsRetryable(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	if _, err := app.DB.Exec(ctx, `WITH target AS (SELECT clock_timestamp()-interval '2 hours' AS expiry)
		UPDATE pixshar_album_purchase SET paid_at=target.expiry-interval '2160 hours',expires_at=target.expiry FROM target WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	bucket := app.Bucket
	app.Bucket = "pixshar-missing-" + ID()
	err := app.purgeExpiredAlbum(ctx)
	app.Bucket = bucket
	if err == nil {
		t.Fatal("purge succeeded against a missing bucket")
	}
	var completed, scheduled bool
	if err := app.DB.QueryRow(ctx, `SELECT purge_completed_at IS NOT NULL,purge_next_at>now() FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&completed, &scheduled); err != nil || completed || !scheduled {
		t.Fatalf("failed purge completed = %v, retry scheduled = %v, error = %v", completed, scheduled, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET purge_started_at=now()-interval '61 minutes',purge_next_at=now()-interval '1 minute' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='1900-01-01' WHERE key=$1 AND prefix`, event+"/"); err != nil {
		t.Fatal(err)
	}
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); err != nil {
		t.Fatalf("retry after storage recovery: %v", err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT purge_completed_at IS NOT NULL FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&completed); err != nil || !completed {
		t.Fatalf("recovered purge completed = %v, %v", completed, err)
	}
}
