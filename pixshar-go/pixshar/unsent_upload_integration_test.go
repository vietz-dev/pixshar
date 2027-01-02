package pixshar

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

// The approved upload fix: a cancelled or abandoned upload must not leave others reading that
// photos are processing or could not be processed.

func (f *photoRetryFixture) reserve(t *testing.T, guest string) string {
	t.Helper()
	digest := sha256.Sum256(f.original)
	file := uploadFile{Name: "bell.jpg", Ext: "jpg", ContentType: "image/jpeg", Size: int64(len(f.original)), Hash: hex.EncodeToString(digest[:])}
	actor := "ADMIN"
	if guest != "" {
		actor = "GUEST"
	}
	var photo string
	if err := pgx.BeginFunc(f.ctx, f.app.DB, func(tx pgx.Tx) error {
		budget, err := lockAlbumUpload(f.ctx, tx, f.event)
		if err != nil {
			return err
		}
		result, err := f.app.initUpload(f.ctx, tx, f.event, actor, guest, "", file, budget)
		if err == nil {
			photo = result["id"].(string)
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return photo
}

func (f *photoRetryFixture) expectCounts(t *testing.T, pending, failed int) {
	t.Helper()
	var counts struct{ Total, Pending, Processed, Failed int }
	if err := f.app.DB.QueryRow(f.ctx, photoCounts, f.event).Scan(&counts); err != nil {
		t.Fatal(err)
	}
	if counts.Total != pending+failed || counts.Pending != pending || counts.Failed != failed {
		t.Fatalf("photo counts = %+v; want %d pending and %d failed", counts, pending, failed)
	}
}

// expireUpload moves every signed URL of the photo past its deadline and lets the worker check it.
func (f *photoRetryFixture) expireUpload(t *testing.T, photo, guest string) {
	t.Helper()
	if guest != "" {
		if _, err := f.app.DB.Exec(f.ctx, `UPDATE pixshar_guest_upload SET probe_at=now()-interval '1 minute',
			expires_at=now()-interval '18 minutes',put_expires_at=now()-interval '18 minutes' WHERE photo_id=$1`, photo); err != nil {
			t.Fatal(err)
		}
		if err := f.app.probeGuestUploads(f.ctx); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET native_probe_at=now()-interval '1 minute',"updatedAt"=now()-interval '18 minutes',
		native_put_expires_at=CASE WHEN native_put_expires_at IS NULL THEN NULL ELSE now()-interval '18 minutes' END WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if err := f.app.probeUploads(f.ctx); err != nil {
		t.Fatal(err)
	}
}

func TestUnsentUploadIsNeverReportedAndExpires(t *testing.T) {
	for name, guest := range map[string]string{"owner": "", "guest": strings.Repeat("a", 64)} {
		t.Run(name, func(t *testing.T) {
			f := newPhotoRetryFixture(t)
			photo := f.reserve(t, guest)
			f.expectCounts(t, 0, 0)

			f.expireUpload(t, photo, guest)
			f.expectCounts(t, 0, 0)
			var kept, cleanup bool
			if err := f.app.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM photo WHERE id=$1),
				EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$2 AND prefix)`, photo, f.event+"/"+photo+"/").Scan(&kept, &cleanup); err != nil {
				t.Fatal(err)
			}
			if kept || !cleanup {
				t.Fatalf("expired unsent photo kept = %v, its storage cleanup queued = %v", kept, cleanup)
			}
		})
	}
}

func TestConfirmedUploadIsReportedUntilItFails(t *testing.T) {
	for name, guest := range map[string]string{"owner": "", "guest": strings.Repeat("a", 64)} {
		t.Run(name, func(t *testing.T) {
			f := newPhotoRetryFixture(t)
			photo := f.reserve(t, guest)
			if err := f.app.completeBatch(f.ctx, f.event, []string{photo}, guest); err != nil {
				t.Fatal(err)
			}
			f.expectCounts(t, 1, 0)
			f.expireUpload(t, photo, guest)
			f.expectStatus(t, photo, "FAILED")
			f.expectCounts(t, 0, 1)
		})
	}
}

func TestAbandonedResendKeepsStoredOriginal(t *testing.T) {
	f := newPhotoRetryFixture(t)
	photo, original := f.addPhoto(t)
	f.put(t, original, f.original)
	digest := sha256.Sum256(f.original)
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET status='FAILED',native_ready_at=NULL,"fileHash"=$2 WHERE id=$1`, photo, hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
	if resent := f.reserve(t, ""); resent != photo {
		t.Fatalf("resent photo = %s; want the failed photo %s", resent, photo)
	}
	f.expireUpload(t, photo, "")
	f.expectStatus(t, photo, "FAILED")
	if _, err := f.app.S3.HeadObject(f.ctx, &s3.HeadObjectInput{Bucket: &f.app.Bucket, Key: &original}); err != nil {
		t.Fatalf("the earlier original is gone: %v", err)
	}
	var cleanup bool
	if err := f.app.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$1)`, f.event+"/"+photo+"/").Scan(&cleanup); err != nil || cleanup {
		t.Fatalf("the earlier original is queued for cleanup: %v, %v", cleanup, err)
	}
}
