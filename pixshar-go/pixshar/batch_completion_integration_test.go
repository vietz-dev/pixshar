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
		if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO pixshar_guest_upload(photo_id,guest,object_key,probe_at,expires_at) VALUES ($1,$2,$3,now()+interval '30 seconds',now()+interval '15 minutes')`, photo, guest, guestKey); err != nil {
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
	failures := 0
	for range 2 {
		if err := f.app.workPhoto(f.ctx); err != nil {
			failures++
		}
	}
	if failures != 1 {
		t.Fatalf("processing returned %d errors, want one checksum rejection", failures)
	}
	f.expectStatus(t, ids[0], "PROCESSED")
	f.expectStatus(t, ids[1], "PENDING")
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
	if err := f.app.DB.QueryRow(f.ctx, `SELECT count(*) FROM photo WHERE "eventId"=$1 AND status='PENDING' AND native_ready_at IS NOT NULL`, f.event).Scan(&ready); err != nil || ready != 200 {
		t.Fatalf("queued %d photos, want 200: %v", ready, err)
	}
	releaseOnce.Do(func() { close(release) })
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatalf("process a queued real photo: %v", err)
	}
	var processed int
	if err := f.app.DB.QueryRow(f.ctx, `SELECT count(*) FROM photo WHERE "eventId"=$1 AND status='PROCESSED'`, f.event).Scan(&processed); err != nil || processed != 1 {
		t.Fatalf("processed %d queued photos, want 1: %v", processed, err)
	}
}
