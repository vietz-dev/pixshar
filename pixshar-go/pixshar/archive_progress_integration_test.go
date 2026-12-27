package pixshar

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

func (f *photoRetryFixture) useStorageProxy(t *testing.T, handler func(http.ResponseWriter, *http.Request, *httputil.ReverseProxy)) *httputil.ReverseProxy {
	t.Helper()
	target, err := url.Parse(os.Getenv("S3_ENDPOINT"))
	if err != nil {
		t.Fatal(err)
	}
	proxy := httputil.NewSingleHostReverseProxy(target)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler(w, r, proxy)
	}))
	t.Cleanup(server.Close)
	originalClient := f.app.S3
	t.Cleanup(func() { f.app.S3 = originalClient })
	f.app.S3 = s3.New(s3.Options{
		BaseEndpoint: aws.String(server.URL), Region: "us-east-1", UsePathStyle: true,
		Credentials:                credentials.NewStaticCredentialsProvider(os.Getenv("S3_ACCESS_KEY"), os.Getenv("S3_SECRET_KEY"), ""),
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired,
		ResponseChecksumValidation: aws.ResponseChecksumValidationWhenRequired,
	})
	return proxy
}

type interruptedBody struct {
	io.ReadCloser
	remaining int
}

func (b *interruptedBody) Read(data []byte) (int, error) {
	if b.remaining == 0 {
		return 0, io.ErrUnexpectedEOF
	}
	if len(data) > b.remaining {
		data = data[:b.remaining]
	}
	n, err := b.ReadCloser.Read(data)
	b.remaining -= n
	return n, err
}

func TestApprovedArchiveRetriesInterruptedStorageRead(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.Debounce = 0
	f.app.DebounceMax = 0
	photo, key := f.addPhoto(t)
	f.put(t, key, f.original)
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatal(err)
	}
	var displayKey string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT "displayKey" FROM photo WHERE id=$1`, photo).Scan(&displayKey); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_job SET status='CANCELLED' WHERE "eventId"=$1 AND quality='ORIGINAL'`, f.event); err != nil {
		t.Fatal(err)
	}
	proxy := f.useStorageProxy(t, func(w http.ResponseWriter, r *http.Request, proxy *httputil.ReverseProxy) {
		proxy.ServeHTTP(w, r)
	})
	var interrupt atomic.Bool
	interrupt.Store(true)
	proxy.ModifyResponse = func(response *http.Response) error {
		if response.Request.Method == http.MethodGet && strings.HasSuffix(response.Request.URL.Path, "/"+displayKey) && interrupt.Load() {
			response.Body = &interruptedBody{ReadCloser: response.Body, remaining: 1024}
		}
		return nil
	}
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	err := f.app.workArchive(ctx)
	interrupt.Store(false)
	if err == nil {
		var state string
		var count int
		queryErr := f.app.DB.QueryRow(ctx, `SELECT status::text,(SELECT count(*) FROM download_archive_part WHERE "jobId"=j.id) FROM download_job j WHERE "eventId"=$1 AND quality='DISPLAY'`, f.event).Scan(&state, &count)
		t.Fatalf("interrupted read returned no error; archive state %s, parts %d, query error %v", state, count, queryErr)
	}
	var status string
	if err := f.app.DB.QueryRow(ctx, `SELECT status::text FROM download_job WHERE "eventId"=$1 AND quality='DISPLAY'`, f.event).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "DEBOUNCING" {
		t.Fatalf("archive status after interrupted read = %s, want DEBOUNCING", status)
	}
	if _, err := f.app.DB.Exec(ctx, `UPDATE download_job SET "debounceUntil"=now()-interval '1 second' WHERE "eventId"=$1 AND quality='DISPLAY'`, f.event); err != nil {
		t.Fatal(err)
	}
	if err := f.app.workArchive(ctx); err != nil {
		t.Fatalf("retry archive: %v", err)
	}
	var archiveKey string
	if err := f.app.DB.QueryRow(ctx, `SELECT j.status::text,p.key FROM download_job j JOIN download_archive_part p ON p."jobId"=j.id WHERE j."eventId"=$1 AND j.quality='DISPLAY'`, f.event).Scan(&status, &archiveKey); err != nil {
		t.Fatal(err)
	}
	if status != "READY" {
		t.Fatalf("retried archive status = %s, want READY", status)
	}
	archiveObject, err := f.app.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &f.app.Bucket, Key: &archiveKey})
	if err != nil {
		t.Fatal(err)
	}
	archiveBytes, err := io.ReadAll(archiveObject.Body)
	_ = archiveObject.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	archive, err := zip.NewReader(bytes.NewReader(archiveBytes), int64(len(archiveBytes)))
	if err != nil || len(archive.File) != 1 {
		t.Fatalf("retried archive is unreadable or has wrong membership: %v", err)
	}
	member, err := archive.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	memberBytes, err := io.ReadAll(member)
	_ = member.Close()
	if err != nil {
		t.Fatal(err)
	}
	displayObject, err := f.app.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &f.app.Bucket, Key: &displayKey})
	if err != nil {
		t.Fatal(err)
	}
	displayBytes, err := io.ReadAll(displayObject.Body)
	_ = displayObject.Body.Close()
	if err != nil || !bytes.Equal(memberBytes, displayBytes) {
		t.Fatalf("retried archive changed the photo bytes: %v", err)
	}
}

func TestApprovedArchiveLeaseRequiresProgressAndRecovers(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.Debounce = 0
	f.app.DebounceMax = 0
	photo, key := f.addPhoto(t)
	f.put(t, key, f.original)
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.expectStatus(t, photo, "PROCESSED")
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_job SET status='CANCELLED' WHERE "eventId"=$1 AND quality='ORIGINAL'`, f.event); err != nil {
		t.Fatal(err)
	}
	job := archiveJob{Token: ID()}
	var originalLease time.Time
	if err := f.app.DB.QueryRow(f.ctx, `UPDATE download_job SET status='BUILDING',native_claim=$2,native_lease_until=clock_timestamp()+interval '30 seconds' WHERE "eventId"=$1 AND quality='DISPLAY' RETURNING id,native_revision,native_lease_until`, f.event, job.Token).Scan(&job.ID, &job.Revision, &originalLease); err != nil {
		t.Fatal(err)
	}
	active, err := f.app.renewArchiveLease(f.ctx, job, false)
	if err != nil || !active {
		t.Fatalf("check stalled lease: active %t, error %v", active, err)
	}
	var lease time.Time
	if err := f.app.DB.QueryRow(f.ctx, `SELECT native_lease_until FROM download_job WHERE id=$1`, job.ID).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	if !lease.Equal(originalLease) {
		t.Fatalf("stalled work extended lease from %s to %s", originalLease, lease)
	}
	active, err = f.app.renewArchiveLease(f.ctx, job, true)
	if err != nil || !active {
		t.Fatalf("renew progressing lease: active %t, error %v", active, err)
	}
	if err := f.app.DB.QueryRow(f.ctx, `SELECT native_lease_until FROM download_job WHERE id=$1`, job.ID).Scan(&lease); err != nil {
		t.Fatal(err)
	}
	if !lease.After(originalLease) {
		t.Fatalf("progress did not extend lease: before %s, after %s", originalLease, lease)
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_job SET native_lease_until=now()-interval '1 second' WHERE id=$1`, job.ID); err != nil {
		t.Fatal(err)
	}
	active, err = f.app.renewArchiveLease(f.ctx, job, true)
	if err != nil || active {
		t.Fatalf("expired claim was renewed: active %t, error %v", active, err)
	}
	if err := f.app.workArchive(f.ctx); err != nil {
		t.Fatalf("recover expired archive: %v", err)
	}
	var status string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT status::text FROM download_job WHERE id=$1`, job.ID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "READY" {
		t.Fatalf("recovered archive status = %s, want READY", status)
	}
}

func TestApprovedArchiveFinishesWhilePhotosArrive(t *testing.T) {
	f := newPhotoRetryFixture(t)
	f.app.Debounce = 0
	f.app.DebounceMax = 0
	first, firstKey := f.addPhoto(t)
	f.put(t, firstKey, f.original)
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatal(err)
	}
	var displayKey string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT "displayKey" FROM photo WHERE id=$1`, first).Scan(&displayKey); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_job SET status='CANCELLED' WHERE "eventId"=$1 AND quality='ORIGINAL'`, f.event); err != nil {
		t.Fatal(err)
	}
	started, release := make(chan struct{}), make(chan struct{})
	var startedOnce, releaseOnce sync.Once
	f.useStorageProxy(t, func(w http.ResponseWriter, r *http.Request, proxy *httputil.ReverseProxy) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/"+displayKey) {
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
	ctx, cancel := context.WithTimeout(f.ctx, 30*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- f.app.workArchive(ctx) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("archive finished before reading the photo: %v", err)
	case <-ctx.Done():
		t.Fatal("archive did not start reading the photo")
	}
	second, secondKey := f.addPhoto(t)
	f.put(t, secondKey, f.original)
	if err := f.app.workPhoto(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.Exec(ctx, `UPDATE download_job SET status='CANCELLED' WHERE "eventId"=$1 AND quality='ORIGINAL'`, f.event); err != nil {
		t.Fatal(err)
	}
	releaseOnce.Do(func() { close(release) })
	if err := <-done; err != nil {
		t.Fatalf("archive interrupted by the new photo: %v", err)
	}
	var status string
	var members int
	if err := f.app.DB.QueryRow(ctx, `SELECT j.status::text,count(e."photoId") FROM download_job j JOIN download_archive_part p ON p."jobId"=j.id JOIN download_archive_part_entry e ON e."partId"=p.id WHERE j."eventId"=$1 AND j.quality='DISPLAY' GROUP BY j.status`, f.event).Scan(&status, &members); err != nil {
		t.Fatal(err)
	}
	if status != "DEBOUNCING" || members != 1 {
		t.Fatalf("first archive status %s, members %d; want DEBOUNCING and 1", status, members)
	}
	if _, err := f.app.DB.Exec(ctx, `UPDATE download_job SET "debounceUntil"=now()-interval '1 second' WHERE "eventId"=$1 AND quality='DISPLAY'`, f.event); err != nil {
		t.Fatal(err)
	}
	if err := f.app.workArchive(ctx); err != nil {
		t.Fatal(err)
	}
	if err := f.app.DB.QueryRow(ctx, `SELECT j.status::text,count(DISTINCT e."photoId") FROM download_job j JOIN download_archive_part p ON p."jobId"=j.id JOIN download_archive_part_entry e ON e."partId"=p.id WHERE j."eventId"=$1 AND j.quality='DISPLAY' AND e."photoId"=ANY($2) GROUP BY j.status`, f.event, []string{first, second}).Scan(&status, &members); err != nil {
		t.Fatal(err)
	}
	if status != "READY" || members != 2 {
		t.Fatalf("reconciled archive status %s, members %d; want READY and 2", status, members)
	}
}
