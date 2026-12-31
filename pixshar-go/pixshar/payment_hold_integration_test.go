package pixshar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func TestApprovedPaymentHoldsSkipUploadProbes(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	guest := strings.Repeat("a", 64)
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_probe_at='2000-01-01' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `INSERT INTO pixshar_guest_upload(photo_id,guest,object_key,probe_at,expires_at)
		VALUES($1,$2,$3,'2000-01-01',now()+interval '15 minutes')`, photo, guest, stagingKey(event, photo, "jpg", guest)); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason='disputed' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	if err := app.probeUploads(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("held admin probe = %v, want no eligible work", err)
	}
	if err := app.probeGuestUploads(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("held guest probe = %v, want no eligible work", err)
	}
	var adminDue, guestDue, ready bool
	if err := app.DB.QueryRow(ctx, `SELECT p.native_probe_at='2000-01-01',g.probe_at='2000-01-01',p.native_ready_at IS NOT NULL
		FROM photo p JOIN pixshar_guest_upload g ON g.photo_id=p.id WHERE p.id=$1`, photo).Scan(&adminDue, &guestDue, &ready); err != nil {
		t.Fatal(err)
	}
	if !adminDue || !guestDue || ready {
		t.Fatalf("held probes changed work: adminDue=%v guestDue=%v ready=%v", adminDue, guestDue, ready)
	}
}

func TestApprovedPaymentHoldsBlockUploadsWithoutRemovingMedia(t *testing.T) {
	for _, reason := range []string{"failed", "refunded", "disputed"} {
		t.Run(reason, func(t *testing.T) {
			app, ctx, event := activePurchaseFixture(t)
			photo := pendingReservationPhoto(t, app, ctx, event)
			if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_ready_at=now() WHERE id=$1`, photo); err != nil {
				t.Fatal(err)
			}
			if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=$2 WHERE event_id=$1`, event, reason); err != nil {
				t.Fatal(err)
			}
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); !errors.Is(err, errPaymentHold) {
				t.Fatalf("%s upload admission = %v, want payment hold", reason, err)
			}
			if _, err := app.claimPhoto(ctx); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("%s photo claim = %v, want no eligible work", reason, err)
			}
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); err != nil {
				t.Fatalf("%s media access = %v", reason, err)
			}
			active, pending, err := albumAccess(ctx, app.DB, event)
			var photos int
			if queryErr := app.DB.QueryRow(ctx, `SELECT count(*) FROM photo WHERE id=$1 AND "eventId"=$2`, photo, event).Scan(&photos); queryErr != nil {
				t.Fatal(queryErr)
			}
			if err != nil || !active || pending || photos != 1 {
				t.Fatalf("%s media access: active=%v pending=%v photos=%d error=%v", reason, active, pending, photos, err)
			}
			if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=NULL WHERE event_id=$1`, event); err != nil {
				t.Fatal(err)
			}
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); err != nil {
				t.Fatalf("upload after hold removal = %v", err)
			}
			claim, err := app.claimPhoto(ctx)
			if err != nil || claim.ID != photo {
				t.Fatalf("photo after hold removal = %#v, error = %v", claim, err)
			}
		})
	}
}

func TestReviewedUploadReadsHoldAfterAlbumLock(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payment, err := app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer payment.Rollback(context.Background())
	if _, err := payment.Exec(ctx, `SELECT id FROM event WHERE id=$1 FOR UPDATE`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := payment.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason='disputed' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	upload, err := app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	uploadPID, paymentPID := upload.Conn().PgConn().PID(), payment.Conn().PgConn().PID()
	result := make(chan error, 1)
	go func() {
		err := lockAlbumForUpload(ctx, upload, event)
		result <- errors.Join(err, upload.Rollback(context.Background()))
	}()
	for {
		var waiting bool
		if err := app.DB.QueryRow(ctx, `SELECT $1::integer=ANY(pg_blocking_pids($2::integer))`, paymentPID, uploadPID).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
	}
	if err := payment.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, errPaymentHold) {
		t.Fatalf("upload waiting behind the dispute = %v, want payment hold", err)
	}
}

func TestReviewedOwnerProbeDoesNotSettleDuringPaymentHold(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_probe_at=now()-interval '1 minute',
		native_put_expires_at=now()-interval '2 minutes' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	payment, err := app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer payment.Rollback(context.Background())
	if _, err := payment.Exec(ctx, `SELECT id FROM event WHERE id=$1 FOR UPDATE`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := payment.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason='refunded' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() { result <- app.probeUploads(ctx) }()
	finished := false
waitForProbe:
	for {
		select {
		case err := <-result:
			if err != nil {
				t.Fatal(err)
			}
			finished = true
			break waitForProbe
		default:
		}
		var waiting bool
		if err := app.DB.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity
			WHERE datname=current_database() AND $1::integer=ANY(pg_blocking_pids(pid)))`, payment.Conn().PgConn().PID()).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
	}
	if err := payment.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if !finished {
		if err := <-result; err != nil {
			t.Fatal(err)
		}
	}
	var status string
	if err := app.DB.QueryRow(ctx, `SELECT status FROM photo WHERE id=$1`, photo).Scan(&status); err != nil || status != "PENDING" {
		t.Fatalf("owner recovery of an expired PUT during the hold = %s, %v; want PENDING", status, err)
	}
}

func TestReviewedOwnerProbeRetiresInvalidExpiredStagingDuringInventoryBlock(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	stage := func(name string, truncate bool) (string, string) {
		t.Helper()
		data, err := os.ReadFile(filepath.Join("..", "..", "tests", "fixtures", "media", name))
		if err != nil {
			t.Fatal(err)
		}
		digest := sha256.Sum256(data)
		file := uploadFile{Name: name, Ext: "jpg", ContentType: "image/jpeg", Size: int64(len(data)), Hash: hex.EncodeToString(digest[:])}
		var photo string
		if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			budget, err := lockAlbumUpload(ctx, tx, event)
			if err != nil {
				return err
			}
			result, err := app.initUpload(ctx, tx, event, "ADMIN", "", "", file, budget)
			if err == nil {
				photo = result["id"].(string)
			}
			return err
		}); err != nil {
			t.Fatal(err)
		}
		var key string
		if err := app.DB.QueryRow(ctx, `SELECT native_upload_key FROM photo WHERE id=$1`, photo).Scan(&key); err != nil {
			t.Fatal(err)
		}
		if truncate {
			data = data[:len(data)-1]
		}
		if _, err := app.S3.PutObject(ctx, &s3.PutObjectInput{
			Bucket: &app.Bucket, Key: &key, Body: bytes.NewReader(data),
			ContentLength: aws.Int64(int64(len(data))), ContentType: aws.String("image/jpeg"),
		}); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if _, err := app.S3.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: &key}); err != nil {
				t.Error(err)
			}
		})
		return photo, key
	}
	valid, _ := stage("parity.jpg", false)
	invalid, invalidKey := stage("exif-2.jpg", true)
	reconcile := func(wantBlocked bool) {
		t.Helper()
		if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_next_at=now() WHERE event_id=$1`, event); err != nil {
			t.Fatal(err)
		}
		if err := app.reconcileAlbumInventory(ctx); err != nil {
			t.Fatal(err)
		}
		var blocked bool
		if err := app.DB.QueryRow(ctx, `SELECT inventory_blocked FROM pixshar_album_purchase WHERE event_id=$1`, event).Scan(&blocked); err != nil || blocked != wantBlocked {
			t.Fatalf("inventory blocked = %v, %v; want %v", blocked, err, wantBlocked)
		}
	}
	reconcile(true)
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_probe_at=now()-interval '1 minute' WHERE id=$1`, valid); err != nil {
		t.Fatal(err)
	}
	if err := app.probeUploads(ctx); err != nil && !errors.Is(err, errInventoryBlocked) {
		t.Fatal(err)
	}
	var ready bool
	if err := app.DB.QueryRow(ctx, `SELECT native_ready_at IS NOT NULL FROM photo WHERE id=$1`, valid).Scan(&ready); err != nil || ready {
		t.Fatalf("valid photo became ready during inventory block: %v, %v", ready, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_put_expires_at=now()-interval '2 minutes',native_probe_at=now()-interval '1 minute' WHERE id=$1`, invalid); err != nil {
		t.Fatal(err)
	}
	probeErr := app.probeUploads(ctx)
	var status string
	if err := app.DB.QueryRow(ctx, `SELECT status FROM photo WHERE id=$1`, invalid).Scan(&status); err != nil || status != "FAILED" {
		t.Fatalf("expired staging with invalid bytes during inventory block = %s, %v; want FAILED", status, err)
	}
	if probeErr != nil {
		t.Fatal(probeErr)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_staging_reservation SET grant_until=now()-interval '1 minute' WHERE object_key=$1`, invalidKey); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at=now() WHERE key=$1 AND NOT prefix`, invalidKey); err != nil {
		t.Fatal(err)
	}
	if err := app.cleanObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := app.S3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &app.Bucket, Key: &invalidKey}); !isMissingObject(err) {
		t.Fatalf("invalid staged object still present: %v", err)
	}
	reconcile(false)
}
