package pixshar

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httputil"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func TestApprovedBatchPreservesGuestIsolationAndVerifiesPhotos(t *testing.T) {
	f := newPhotoRetryFixture(t)
	guest := strings.Repeat("a", 64)
	otherGuest := strings.Repeat("b", 64)
	ids := make([]string, 0, 2)
	digest := sha256.Sum256(f.original)
	for i := 0; i < 2; i++ {
		photo, _ := f.addPhoto(t)
		canonical := stagingKey(f.event, photo, "jpg", "")
		guestKey := stagingKey(f.event, photo, "jpg", guest)
		hash := hex.EncodeToString(digest[:])
		if i == 1 {
			hash = strings.Repeat("0", 64)
		}
		if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET native_upload_key=$2,native_expected_size=$3,"fileHash"=$4,native_ready_at=NULL WHERE id=$1`, photo, canonical, len(f.original), hash); err != nil {
			t.Fatal(err)
		}
		if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO pixshar_guest_upload(photo_id,guest,object_key,photographer_name,probe_at,expires_at) VALUES ($1,$2,$3,'Alex',now()+interval '30 seconds',now()+interval '15 minutes')`, photo, guest, guestKey); err != nil {
			t.Fatal(err)
		}
		if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO pixshar_object_cleanup(key,prefix,scheduled_at) VALUES ($1,false,now()+interval '16 minutes')`, guestKey); err != nil {
			t.Fatal(err)
		}
		f.put(t, guestKey, f.original)
		ids = append(ids, photo)
	}
	if err := f.app.completeBatch(f.ctx, f.event, ids, otherGuest); !errors.Is(err, uploadMissing) {
		t.Fatalf("another guest completed the batch: %v", err)
	}
	if err := f.app.completeBatch(f.ctx, f.event, ids, guest); err != nil {
		t.Fatalf("authorized guest completion: %v", err)
	}
	for i, id := range ids {
		var ready bool
		var selected string
		var cleanup bool
		if err := f.app.DB.QueryRow(f.ctx, `SELECT native_ready_at IS NOT NULL,native_upload_key,
			EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$2 AND NOT prefix)
			FROM photo WHERE id=$1`, id, stagingKey(f.event, id, "jpg", guest)).Scan(&ready, &selected, &cleanup); err != nil {
			t.Fatal(err)
		}
		if ready || selected != stagingKey(f.event, id, "jpg", "") || !cleanup {
			t.Fatalf("unverified guest photo %d was adopted or lost cleanup", i)
		}
	}
	for range 2 {
		if err := f.app.probeGuestUploads(f.ctx); err != nil {
			t.Fatalf("probe guest upload: %v", err)
		}
	}
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatalf("process verified guest photo: %v", err)
	}
	f.expectStatus(t, ids[0], "PROCESSED")
	var credit string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT "photographerName" FROM photo WHERE id=$1`, ids[0]).Scan(&credit); err != nil || credit != "Alex" {
		t.Fatalf("verified guest upload credit: got %q, err %v", credit, err)
	}
	f.expectStatus(t, ids[1], "PENDING")
	var ready, cleanup bool
	if err := f.app.DB.QueryRow(f.ctx, `SELECT native_ready_at IS NOT NULL,
		EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$2 AND NOT prefix)
		FROM photo WHERE id=$1`, ids[1], stagingKey(f.event, ids[1], "jpg", guest)).Scan(&ready, &cleanup); err != nil {
		t.Fatal(err)
	}
	if ready || !cleanup {
		t.Fatal("mismatched guest upload was adopted or lost cleanup")
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE pixshar_guest_upload SET probe_at=now(),
		expires_at=now()-interval '18 minutes' WHERE photo_id=$1 AND guest=$2`, ids[1], guest); err != nil {
		t.Fatal(err)
	}
	if err := f.app.probeGuestUploads(f.ctx); err != nil {
		t.Fatalf("expire the rejected guest grant: %v", err)
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET native_probe_at=now(),
		"updatedAt"=now()-interval '18 minutes' WHERE id=$1`, ids[1]); err != nil {
		t.Fatal(err)
	}
	if err := f.app.probeUploads(f.ctx); err != nil {
		t.Fatalf("expire the abandoned reservation: %v", err)
	}
	f.expectStatus(t, ids[1], "FAILED")
	key := stagingKey(f.event, ids[1], "jpg", guest)
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE pixshar_object_cleanup SET scheduled_at='2000-01-01' WHERE key=$1`, key); err != nil {
		t.Fatal(err)
	}
	if err := f.app.cleanObjects(f.ctx); err != nil {
		t.Fatalf("clean the rejected staging object: %v", err)
	}
	_, err := f.app.S3.HeadObject(f.ctx, &s3.HeadObjectInput{Bucket: &f.app.Bucket, Key: &key})
	if !isMissingObject(err) {
		t.Fatalf("rejected staging object still exists: %v", err)
	}
}

func TestApprovedTwoHundredPhotoCompletionDoesNotReadOriginals(t *testing.T) {
	f := newPhotoRetryFixture(t)
	input := filepath.Join("testdata", "bell-60mp.jpg")
	variants, err := f.app.renderVariants(f.ctx, "jpg:"+input, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, err := os.ReadFile(variants.Display)
	if err != nil || len(base) < 2 || base[0] != 0xff || base[1] != 0xd8 {
		t.Fatalf("read the real JPEG fixture: %v", err)
	}
	ids := make([]string, 0, 200)
	for i := 0; i < 200; i++ {
		photo, _ := f.addPhoto(t)
		stage := stagingKey(f.event, photo, "jpg", "")
		data := make([]byte, 0, len(base)+8)
		data = append(data, base[:2]...)
		data = append(data, 0xff, 0xef, 0, 6, 0, 0, byte(i>>8), byte(i))
		data = append(data, base[2:]...)
		hash := sha256.Sum256(data)
		if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET native_upload_key=$2,native_expected_size=$3,"fileHash"=$4,native_ready_at=NULL WHERE id=$1`, photo, stage, len(data), hex.EncodeToString(hash[:])); err != nil {
			t.Fatal(err)
		}
		f.put(t, stage, data)
		ids = append(ids, photo)
	}
	badIDs := append([]string(nil), ids...)
	badIDs[len(badIDs)-1] = ID()
	if err := f.app.completeBatch(f.ctx, f.event, badIDs, ""); !errors.Is(err, uploadMissing) {
		t.Fatalf("batch with a foreign photo: got %v, want photo not found", err)
	}
	var ready int
	if err := f.app.DB.QueryRow(f.ctx, `SELECT count(*) FROM photo WHERE "eventId"=$1 AND native_ready_at IS NOT NULL`, f.event).Scan(&ready); err != nil || ready != 0 {
		t.Fatalf("invalid batch queued %d photos: %v", ready, err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	f.useStorageProxy(t, func(w http.ResponseWriter, r *http.Request, proxy *httputil.ReverseProxy) {
		if r.Method == http.MethodGet {
			startedOnce.Do(func() { close(started) })
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
		}
		proxy.ServeHTTP(w, r)
	})
	t.Cleanup(func() { releaseOnce.Do(func() { close(release) }) })
	ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
	defer cancel()
	if err := f.app.completeBatch(ctx, f.event, ids, ""); err != nil {
		t.Fatalf("complete 200 photos while object reads are held: %v", err)
	}
	select {
	case <-started:
		t.Fatal("batch completion read an original before returning")
	default:
	}
	if err := f.app.DB.QueryRow(f.ctx, `SELECT count(*) FROM photo WHERE "eventId"=$1 AND status='PENDING' AND native_ready_at IS NULL AND native_probe_at<=now()`, f.event).Scan(&ready); err != nil || ready != 200 {
		t.Fatalf("scheduled %d verification probes, want 200: %v", ready, err)
	}
	releaseOnce.Do(func() { close(release) })
	if err := f.app.probeUploads(f.ctx); err != nil {
		t.Fatalf("verify a staged real photo: %v", err)
	}
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatalf("process a verified real photo: %v", err)
	}
	var processed int
	if err := f.app.DB.QueryRow(f.ctx, `SELECT count(*) FROM photo WHERE "eventId"=$1 AND status='PROCESSED'`, f.event).Scan(&processed); err != nil || processed != 1 {
		t.Fatalf("processed %d queued photos, want 1: %v", processed, err)
	}
	workerCtx, stop := context.WithCancel(f.ctx)
	workerDone := make(chan error, 1)
	go func() { workerDone <- f.app.Work(workerCtx) }()
	defer func() {
		stop()
		if err := <-workerDone; err != nil {
			t.Errorf("stop worker: %v", err)
		}
	}()
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var verified int
		if err := f.app.DB.QueryRow(f.ctx, `SELECT count(*) FROM photo WHERE "eventId"=$1
			AND (native_ready_at IS NOT NULL OR status IN ('PROCESSING','PROCESSED'))`, f.event).Scan(&verified); err != nil {
			t.Fatal(err)
		}
		if verified == len(ids) {
			break
		}
		select {
		case <-deadline.C:
			t.Fatalf("worker verified %d of %d uploads within 20 seconds", verified, len(ids))
		case <-ticker.C:
		}
	}
}

func TestGuestRecoveryCreditsTheAttemptWhoseBytesArrived(t *testing.T) {
	f := newPhotoRetryFixture(t)
	guest := strings.Repeat("a", 64)
	photo, _ := f.addPhoto(t)
	digest := sha256.Sum256(f.original)
	canonical := stagingKey(f.event, photo, "jpg", "")
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET native_upload_key=$2,native_expected_size=$3,"fileHash"=$4,native_ready_at=NULL,"photographerName"=NULL WHERE id=$1`, photo, canonical, len(f.original), hex.EncodeToString(digest[:])); err != nil {
		t.Fatal(err)
	}
	first := strings.Repeat("1", 64)
	second := strings.Repeat("2", 64)
	firstKey := stagingKey(f.event, photo, "jpg", guest+"-"+first)
	secondKey := stagingKey(f.event, photo, "jpg", guest+"-"+second)
	if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO pixshar_guest_upload(photo_id,guest,attempt,object_key,photographer_name,probe_at,expires_at) VALUES
		($1,$2,$3,$4,'Alex',now()-interval '2 seconds',now()+interval '15 minutes'),
		($1,$2,$5,$6,'Pat',now()-interval '1 second',now()+interval '15 minutes')`, photo, guest, first, firstKey, second, secondKey); err != nil {
		t.Fatal(err)
	}
	f.put(t, secondKey, f.original)
	for range 2 {
		if err := f.app.probeGuestUploads(f.ctx); err != nil {
			t.Fatalf("probe guest attempt: %v", err)
		}
	}
	var credit, selected string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT "photographerName",native_upload_key FROM photo WHERE id=$1`, photo).Scan(&credit, &selected); err != nil || credit != "Pat" || selected != secondKey {
		t.Fatalf("recovery credit %q and key %q, err %v", credit, selected, err)
	}
}
