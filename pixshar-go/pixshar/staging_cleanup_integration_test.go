package pixshar

import (
	"bytes"
	"context"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func TestApprovedStagingCleanupWaitsForOutstandingGrant(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	data, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	key := stagingKey(event, photo, "heic", "")
	t.Cleanup(func() {
		if _, err := app.S3.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: aws.String(key)}); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &app.Bucket, Key: &key, Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data)))}); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		if err := reserveOriginal(ctx, tx, event, photo, int64(len(data))); err != nil {
			return err
		}
		if err := reserveStaging(ctx, tx, event, photo, key, int64(len(data)), time.Now().Add(time.Hour)); err != nil {
			return err
		}
		return enqueueCleanup(ctx, tx, key, false, 0)
	}); err != nil {
		t.Fatal(err)
	}
	makeDue := func() {
		t.Helper()
		if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='1900-01-01' WHERE key=$1 AND NOT prefix`, key); err != nil {
			t.Fatal(err)
		}
	}
	makeDue()
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if size, err := app.objectSize(ctx, key); err != nil || size != int64(len(data)) {
		t.Fatalf("protected staging object size = %d, %v; want %d", size, err, len(data))
	}
	var scheduledAfterNow bool
	if err := app.DB.QueryRow(ctx, `SELECT scheduled_at>now() FROM pixshar_object_cleanup WHERE key=$1 AND NOT prefix`, key).Scan(&scheduledAfterNow); err != nil || !scheduledAfterNow {
		t.Fatalf("cleanup deferred = %v, %v", scheduledAfterNow, err)
	}
	// No signed grant was issued for this fixture; advance its recorded deadline to exercise cleanup.
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_staging_reservation SET grant_until=now()-interval '1 minute' WHERE object_key=$1`, key); err != nil {
		t.Fatal(err)
	}
	makeDue()
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if size, err := app.objectSize(ctx, key); err != nil || size != 0 {
		t.Fatalf("cleaned staging object size = %d, %v; want zero", size, err)
	}
	var exists bool
	if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_staging_reservation WHERE object_key=$1)`, key).Scan(&exists); err != nil || exists {
		t.Fatalf("staging reservation remains = %v, %v", exists, err)
	}
}
