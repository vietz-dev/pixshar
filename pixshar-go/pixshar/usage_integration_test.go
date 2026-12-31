package pixshar

import (
	"bytes"
	"context"
	"errors"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func TestApprovedUsageFactsPersistAcrossRetriesAndRollback(t *testing.T) {
	app, ctx, event, purchase, admin, _ := pendingPurchaseFixture(t)
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	photo := pendingReservationPhoto(t, app, ctx, event)
	var payment string
	for range 2 {
		if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			var err error
			payment, err = createCheckoutPayment(ctx, tx, purchase, "gross")
			return err
		}); err != nil {
			t.Fatal(err)
		}
	}
	if payment == "" {
		t.Fatal("payment was not created")
	}
	_, _, otherEvent, _, _ := purchaseFixture(t)
	if err := recordUsage(ctx, app.DB, "order", payment, otherEvent, 1); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("reusing an order source for another album = %v, want conflict", err)
	}
	for range 2 {
		err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			if _, err := attestAlbumPayment(ctx, tx, purchase, admin, "invoice-usage-test"); err != nil {
				return err
			}
			return reserveOriginal(ctx, tx, event, photo, 4_000_000)
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	rollback := errors.New("roll back this transaction")
	err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		if err := recordUsage(ctx, tx, "download_link", "rolled-back-link", event, 1); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("rollback error = %v", err)
	}
	for kind, expected := range map[string]int64{"order": 1, "activation": 1, "quota_reserved": 4_000_000, "download_link": 0} {
		var count, units int64
		if err := app.DB.QueryRow(ctx, `SELECT count(*),COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE album_id=$1 AND kind=$2`, event, kind).Scan(&count, &units); err != nil {
			t.Fatal(err)
		}
		wantCount := int64(1)
		if kind == "download_link" {
			wantCount = 0
		}
		if count != wantCount || units != expected {
			t.Errorf("%s: %d facts and %d units, want %d and %d", kind, count, units, wantCount, expected)
		}
	}
}

func TestApprovedUsageRecordsExpiryOnce(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.DB.Exec(ctx, `WITH target AS (SELECT clock_timestamp()-interval '2 hours' AS expiry)
		UPDATE pixshar_album_purchase SET paid_at=target.expiry-interval '2160 hours',expires_at=target.expiry
		FROM target WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); err != nil {
		t.Fatal(err)
	}
	if err := app.purgeExpiredAlbum(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("repeated expiry cleanup = %v, want no due album", err)
	}
	var count int
	if err := app.DB.QueryRow(ctx, `SELECT count(*) FROM pixshar_usage_fact WHERE album_id=$1 AND kind='expiry'`, event).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatalf("expiry facts = %d, want 1", count)
	}
}

func TestApprovedUsageRecordsObservedStorageSamples(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	app.Bucket = "pixshar-usage-" + ID()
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
	photo, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	key := event + "/sample/original.heic"
	if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: aws.String(key), Body: bytes.NewReader(photo), ContentLength: aws.Int64(int64(len(photo)))}); err != nil {
		t.Fatal(err)
	}
	var purchase string
	if err := app.DB.QueryRow(ctx, `SELECT id FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&purchase); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		return app.reconcileAlbumInventoryLocked(ctx, tx, purchase, event)
	}); err != nil {
		t.Fatal(err)
	}
	for kind, want := range map[string]int64{"storage_original": 0, "storage_objects": int64(len(photo)), "storage_multipart": 0} {
		var got int64
		if err := app.DB.QueryRow(ctx, `SELECT units FROM pixshar_usage_fact WHERE album_id=$1 AND kind=$2`, event, kind).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("%s = %d bytes, want %d", kind, got, want)
		}
	}
}
