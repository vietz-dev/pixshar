package pixshar

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

type archiveCountTracer struct{ reads atomic.Int64 }

func (t *archiveCountTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(data.SQL)), "select count(*) from photo") {
		t.reads.Add(1)
	}
	return ctx
}

func (*archiveCountTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

type countedArchiveCredentials struct {
	provider aws.CredentialsProvider
	reads    atomic.Int64
}

func (c *countedArchiveCredentials) Retrieve(ctx context.Context) (aws.Credentials, error) {
	c.reads.Add(1)
	return c.provider.Retrieve(ctx)
}

type partialArchiveDelete struct {
	client   *s3.Client
	bucket   string
	deleted  string
	survivor string
	paused   chan struct{}
	resume   chan struct{}
}

func (c partialArchiveDelete) Do(r *http.Request) (*http.Response, error) {
	if r.Method != http.MethodPost || !r.URL.Query().Has("delete") {
		return http.DefaultClient.Do(r)
	}
	if _, err := c.client.DeleteObject(r.Context(), &s3.DeleteObjectInput{Bucket: &c.bucket, Key: &c.deleted}); err != nil {
		return nil, err
	}
	close(c.paused)
	select {
	case <-c.resume:
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
	body := fmt.Sprintf(`<DeleteResult xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Deleted><Key>%s</Key></Deleted><Error><Key>%s</Key><Code>AccessDenied</Code></Error></DeleteResult>`, c.deleted, c.survivor)
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"application/xml"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func TestApprovedArchivePrivacyReconcilesRolledBackPartialPurge(t *testing.T) {
	f := newPhotoRetryFixture(t)
	originalPool := f.app.DB
	tracer := &archiveCountTracer{}
	poolConfig := originalPool.Config()
	poolConfig.ConnConfig.Tracer = tracer
	tracedPool, err := pgxpool.NewWithConfig(f.ctx, poolConfig)
	if err != nil {
		t.Fatal(err)
	}
	f.app.DB = tracedPool
	defer func() { f.app.DB = originalPool; tracedPool.Close() }()
	first, firstKey := f.addPhoto(t)
	second, secondKey := f.addPhoto(t)
	for _, key := range []string{firstKey, secondKey} {
		f.put(t, key, f.original)
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET status='PROCESSED',"displayKey"="originalKey","thumbKey"="originalKey" WHERE id=ANY($1)`, []string{first, second}); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(f.ctx, f.app.DB, func(tx pgx.Tx) error { return f.app.scheduleArchives(f.ctx, tx, f.event, false) }); err != nil {
		t.Fatal(err)
	}
	var job string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT id FROM download_job WHERE "eventId"=$1 AND quality='DISPLAY'`, f.event).Scan(&job); err != nil {
		t.Fatal(err)
	}
	partIDs := []string{ID(), ID()}
	keys := []string{f.event + "/legacy-affected.zip", f.event + "/archive/unaffected.zip"}
	var affectedArchive []byte
	for i, photo := range []string{first, second} {
		var archive bytes.Buffer
		if err := f.app.writeArchive(f.ctx, &archive, f.event, "event", []archivePhoto{{ID: photo, Source: []string{firstKey, secondKey}[i]}}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			affectedArchive = bytes.Clone(archive.Bytes())
		}
		if _, err := f.app.S3.PutObject(f.ctx, &s3.PutObjectInput{Bucket: &f.app.Bucket, Key: &keys[i], Body: bytes.NewReader(archive.Bytes())}); err != nil {
			t.Fatal(err)
		}
		status := "READY"
		if i == 1 {
			status = "STALE"
		}
		if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO download_archive_part(id,"jobId","partIndex",key,"sizeBytes",status,"membershipSig",generation,"photoCount","createdAt","updatedAt") VALUES($1,$2,$3,$4,$5,$6,'fixture',1,1,now(),now())`, partIDs[i], job, i+1, keys[i], archive.Len(), status); err != nil {
			t.Fatal(err)
		}
		if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO download_archive_part_entry(id,"partId","photoId") VALUES($1,$2,$3)`, ID(), partIDs[i], photo); err != nil {
			t.Fatal(err)
		}
	}
	visible, err := f.app.archivePartsVisible(f.ctx, job, f.event)
	if err != nil || len(visible) != 2 || len(visible[0].Members) != 0 {
		t.Fatalf("guest archive metadata included membership: %#v, error %v", visible, err)
	}
	workerParts, err := f.app.archiveParts(f.ctx, job)
	if err != nil || len(workerParts) != 2 || len(workerParts[0].Members) != 1 {
		t.Fatalf("worker archive membership was not retained: %#v, error %v", workerParts, err)
	}
	function := "reject_delete_" + ID()
	trigger := fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'fixture rollback'; END $$;
        CREATE TRIGGER reject_photo_delete BEFORE DELETE ON photo FOR EACH ROW WHEN (OLD.id = '%s') EXECUTE FUNCTION %s()`, function, first, function)
	if _, err := f.app.DB.Exec(f.ctx, trigger); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.app.DB.Exec(f.ctx, "DROP FUNCTION "+function+"() CASCADE") })
	client := laraveltest.New(t, laravel.Options{
		Services: func(*config.Env, *laravel.App) any { return f.app },
		Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
			r.Delete("/events/{event}/photos/{photo}", func(r *web.Request) *web.Response { return DeletePhotos(r, r.PathValue("event")) })
			r.Delete("/events/{event}/photos", func(r *web.Request) *web.Response { return DeletePhotos(r, r.PathValue("event")) })
			r.Get("/gallery/{slug}/download", func(r *web.Request) *web.Response { return GuestArchives(r, f.event) })
			r.Get("/events/{event}/download/status", func(r *web.Request) *web.Response { return ArchiveStatus(r, f.event) })
		}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": ""}))
	before := tracer.reads.Load()
	client.Get("/api/gallery/event/download").AssertStatus(200).AssertJSONCount("variants.DISPLAY.parts", 2)
	if got := tracer.reads.Load() - before; got != 0 {
		t.Fatalf("guest archive GET executed %d gallery photo counts, want 0", got)
	}
	client.Get("/api/events/"+f.event+"/download/status?quality=DISPLAY").AssertStatus(200).AssertJSONPath("totalPhotos", 2)
	if got := tracer.reads.Load() - before; got != 1 {
		t.Fatalf("admin archive status executed %d gallery photo counts, want 1", got)
	}
	survivor := f.event + "/archive/survivor.zip"
	if _, err := f.app.S3.PutObject(f.ctx, &s3.PutObjectInput{Bucket: &f.app.Bucket, Key: &survivor, Body: bytes.NewReader(affectedArchive)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_archive_part SET key=$2 WHERE id=$1`, partIDs[0], survivor); err != nil {
		t.Fatal(err)
	}
	conn, release, err := f.app.lockArchivePrivacy(f.ctx, f.event)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if release != nil {
			release()
		}
	}()
	if _, err := conn.Exec(f.ctx, `INSERT INTO pixshar_archive_privacy(id,event_id,photo_ids) VALUES($1,$2,$3)`, ID(), f.event, []string{first}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(f.ctx, time.Second)
	err = f.app.reconcileArchivePrivacy(ctx, f.event)
	cancel()
	if err != nil {
		t.Fatalf("archive polling waited for the purge lock: %v", err)
	}
	client.Get("/api/gallery/event/download").AssertStatus(200).AssertJSONCount("variants.DISPLAY.parts", 0)
	release()
	release = nil
	client.Get("/api/gallery/event/download").AssertStatus(200).AssertJSONCount("variants.DISPLAY.parts", 1)
	var queued bool
	if err := f.app.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$1 AND NOT prefix)`, survivor).Scan(&queued); err != nil || !queued {
		t.Fatalf("surviving archive cleanup queued = %v, error %v", queued, err)
	}
	purged := f.event + "/archive/purged.zip"
	if _, err := f.app.S3.PutObject(f.ctx, &s3.PutObjectInput{Bucket: &f.app.Bucket, Key: &purged, Body: bytes.NewReader(affectedArchive)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.Exec(f.ctx, `DELETE FROM pixshar_object_cleanup WHERE key=$1`, survivor); err != nil {
		t.Fatal(err)
	}
	exerciseArchiveOverlap(t, f, job, partIDs[0], first, purged, survivor)
	for _, single := range []bool{true, false} {
		if _, err := f.app.S3.PutObject(f.ctx, &s3.PutObjectInput{Bucket: &f.app.Bucket, Key: &keys[0], Body: bytes.NewReader(affectedArchive)}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_archive_part SET key=$2,status='READY' WHERE id=$1`, partIDs[0], keys[0]); err != nil {
			t.Fatal(err)
		}
		path := "/api/events/" + f.event + "/photos"
		if single {
			client.Delete(path + "/" + first).AssertStatus(500)
		} else {
			client.DeleteJSON(path, map[string]any{"photoIds": []string{first}}).AssertStatus(500)
		}
		signed, err := f.app.Browser.PresignGetObject(f.ctx, &s3.GetObjectInput{Bucket: &f.app.Bucket, Key: &keys[0]})
		if err != nil {
			t.Fatal(err)
		}
		response, err := http.Get(signed.URL)
		if err != nil {
			t.Fatal(err)
		}
		_ = response.Body.Close()
		if response.StatusCode != http.StatusNotFound {
			t.Fatalf("purged archive returned HTTP %d, want 404", response.StatusCode)
		}
		client.Get("/api/gallery/event/download").AssertStatus(200).
			AssertJSONCount("variants.DISPLAY.parts", 1).
			AssertJSONPath("variants.DISPLAY.parts.0.rebuilding", true)
		var affectedKey, affectedStatus, retainedKey, retainedStatus string
		if err := f.app.DB.QueryRow(f.ctx, `SELECT key,status FROM download_archive_part WHERE id=$1`, partIDs[0]).Scan(&affectedKey, &affectedStatus); err != nil {
			t.Fatal(err)
		}
		if err := f.app.DB.QueryRow(f.ctx, `SELECT key,status FROM download_archive_part WHERE id=$1`, partIDs[1]).Scan(&retainedKey, &retainedStatus); err != nil {
			t.Fatal(err)
		}
		if affectedKey != "" || affectedStatus != "STALE" {
			t.Fatalf("affected part = %q %s, want empty STALE part", affectedKey, affectedStatus)
		}
		if retainedKey != keys[1] || retainedStatus != "STALE" {
			t.Fatalf("unaffected part = %q %s, want its original STALE key", retainedKey, retainedStatus)
		}
		object, err := f.app.S3.GetObject(f.ctx, &s3.GetObjectInput{Bucket: &f.app.Bucket, Key: &keys[1]})
		if err != nil {
			t.Fatal(err)
		}
		_ = object.Body.Close()
	}
}

func exerciseArchiveOverlap(t *testing.T, f *photoRetryFixture, job, affectedPart, photo, purged, survivor string) {
	t.Helper()
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE download_archive_part SET key=$2,status='READY' WHERE id=$1`, affectedPart, purged); err != nil {
		t.Fatal(err)
	}
	survivorPart := ID()
	if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO download_archive_part(id,"jobId","partIndex",key,"sizeBytes",status,"membershipSig",generation,"photoCount","createdAt","updatedAt") VALUES($1,$2,3,$3,1,'READY','fixture',1,1,now(),now())`, survivorPart, job, survivor); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO download_archive_part_entry(id,"partId","photoId") VALUES($1,$2,$3)`, ID(), survivorPart, photo); err != nil {
		t.Fatal(err)
	}
	original, originalBrowser := f.app.S3, f.app.Browser
	paused, resume := make(chan struct{}), make(chan struct{})
	options := original.Options()
	counter := &countedArchiveCredentials{provider: options.Credentials}
	options.Credentials = counter
	f.app.Browser = s3.NewPresignClient(s3.New(options))
	options.HTTPClient = partialArchiveDelete{client: original, bucket: f.app.Bucket, deleted: purged, survivor: survivor, paused: paused, resume: resume}
	f.app.S3 = s3.New(options)
	defer func() { f.app.S3, f.app.Browser = original, originalBrowser }()
	env := config.ReadEnv(".").With(map[string]string{"APP_ENV": "testing", "DATABASE_URL": ""})
	captured := make(chan Object, 2)
	app, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return f.app }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Delete("/events/{event}/photos/{photo}", func(r *web.Request) *web.Response { return DeletePhotos(r, r.PathValue("event")) })
		r.Get("/gallery/{slug}/download", Guest(GuestArchives))
		r.Get("/gallery/{slug}/download/stream", Guest(ArchiveStream)).Timeout(0)
		r.Get("/gallery/{slug}/capture", Guest(func(r *web.Request, id string) *web.Response {
			value, err := guestArchiveState(r, id)
			if err != nil {
				return failure(err)
			}
			captured <- value
			return jsonResponse(value)
		}))
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	server := httptest.NewServer(app)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	base := "http://pixshar-archive-test.localhost:" + port
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	httpClient := &http.Client{Transport: transport}
	ctx, cancel := context.WithTimeout(f.ctx, 20*time.Second)
	defer cancel()
	request := func(method, path string) *http.Response {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: f.app.CookiePrefix + "gallery_" + f.event, Value: f.app.galleryToken(f.event, 0)})
		response, err := httpClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	path := "/api/gallery/" + f.event + "/download"
	stream := request(http.MethodGet, path+"/stream")
	if stream.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(stream.Body)
		t.Fatalf("authenticated archive stream returned %d: %s", stream.StatusCode, body)
	}
	defer stream.Body.Close()
	scanner := bufio.NewScanner(stream.Body)
	readParts := func() []struct {
		URL string `json:"url"`
	} {
		t.Helper()
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: ") || !strings.HasPrefix(strings.TrimPrefix(line, "data: "), "{") {
				continue
			}
			var value struct {
				Variants map[string]struct {
					Parts []struct {
						URL string `json:"url"`
					} `json:"parts"`
				} `json:"variants"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &value); err != nil {
				t.Fatal(err)
			}
			return value.Variants["DISPLAY"].Parts
		}
		t.Fatalf("archive stream ended before an update: %v", scanner.Err())
		return nil
	}
	initial := readParts()
	probeCtx, stopProbe := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer stopProbe()
	probeReq, err := http.NewRequestWithContext(probeCtx, http.MethodGet, base+path+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	probeReq.AddCookie(&http.Cookie{Name: f.app.CookiePrefix + "gallery_" + f.event, Value: f.app.galleryToken(f.event, 0)})
	probe, err := httpClient.Do(probeReq)
	if err != nil || probe.StatusCode != http.StatusOK {
		t.Fatalf("idle archive stream failed: %v", err)
	}
	probeScanner := bufio.NewScanner(probe.Body)
	for probeScanner.Scan() {
		if strings.HasPrefix(probeScanner.Text(), "data: {") {
			break
		}
	}
	signedBeforeIdle := counter.reads.Load()
	if signedBeforeIdle < 6 {
		t.Fatalf("initial archive frames signed %d links, want at least 6", signedBeforeIdle)
	}
	for probeScanner.Scan() {
	}
	_ = probe.Body.Close()
	if probeCtx.Err() != context.DeadlineExceeded {
		t.Fatalf("idle archive stream ended unexpectedly: %v", probeScanner.Err())
	}
	if signedAfterIdle := counter.reads.Load(); signedAfterIdle != signedBeforeIdle {
		t.Fatalf("unchanged streams signed %d extra archive links", signedAfterIdle-signedBeforeIdle)
	}
	if len(initial) != 3 {
		t.Fatalf("initial archive stream has %d parts, want 3", len(initial))
	}
	var deadURL string
	for _, part := range initial {
		if strings.Contains(part.URL, "/archive/purged.zip?") {
			deadURL = part.URL
		}
	}
	if deadURL == "" {
		t.Fatal("initial stream did not contain the archive selected for deletion")
	}
	deleteDone := make(chan int, 1)
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/api/events/"+f.event+"/photos/"+photo, nil)
		response, err := httpClient.Do(req)
		if err != nil {
			deleteDone <- 0
			return
		}
		defer response.Body.Close()
		deleteDone <- response.StatusCode
	}()
	defer func() {
		select {
		case <-resume:
		default:
			close(resume)
		}
	}()
	select {
	case <-paused:
	case <-ctx.Done():
		t.Fatal("partial purge did not reach the storage failure")
	}
	dead, err := http.Get(deadURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = dead.Body.Close()
	if dead.StatusCode != http.StatusNotFound {
		t.Fatalf("partially purged signed URL returned %d, want 404", dead.StatusCode)
	}
	guest := request(http.MethodGet, path)
	var body struct {
		Variants map[string]struct {
			Parts []struct {
				URL string `json:"url"`
			} `json:"parts"`
		} `json:"variants"`
	}
	if guest.StatusCode != http.StatusOK || json.NewDecoder(guest.Body).Decode(&body) != nil {
		t.Fatalf("authenticated archive GET returned %d or invalid JSON", guest.StatusCode)
	}
	_ = guest.Body.Close()
	if len(body.Variants["DISPLAY"].Parts) != 0 {
		t.Fatal("authenticated archive GET returned a link while purge was in progress")
	}
	if parts := readParts(); len(parts) != 0 {
		t.Fatalf("open archive stream retained %d parts during purge", len(parts))
	}
	close(resume)
	if status := <-deleteDone; status != http.StatusInternalServerError {
		t.Fatalf("partial deletion returned %d, want 500", status)
	}
	guest = request(http.MethodGet, path)
	if guest.StatusCode != http.StatusOK || json.NewDecoder(guest.Body).Decode(&body) != nil {
		t.Fatalf("archive recovery GET returned %d or invalid JSON", guest.StatusCode)
	}
	_ = guest.Body.Close()
	if len(body.Variants["DISPLAY"].Parts) != 1 || strings.Contains(body.Variants["DISPLAY"].Parts[0].URL, "/archive/purged.zip?") {
		t.Fatal("archive recovery did not retain only the unaffected part")
	}
	if parts := readParts(); len(parts) != 1 || strings.Contains(parts[0].URL, "/archive/purged.zip?") {
		t.Fatal("open archive stream did not restore the unaffected part")
	}
	var queued bool
	if err := f.app.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_object_cleanup WHERE key=$1 AND NOT prefix)`, survivor).Scan(&queued); err != nil || !queued {
		t.Fatalf("partially purged survivor cleanup queued = %v, error %v", queued, err)
	}
	lockedEvent, err := f.app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lockedEvent.Rollback(context.Background())
	if _, err := lockedEvent.Exec(ctx, `SELECT id FROM event WHERE id=$1 FOR NO KEY UPDATE`, f.event); err != nil {
		t.Fatal(err)
	}
	go func() {
		req, _ := http.NewRequestWithContext(ctx, http.MethodDelete, base+"/api/events/"+f.event+"/photos/"+ID(), nil)
		response, err := httpClient.Do(req)
		if err != nil {
			deleteDone <- 0
			return
		}
		defer response.Body.Close()
		deleteDone <- response.StatusCode
	}()
	if parts := readParts(); len(parts) != 0 {
		t.Fatal("open stream did not withdraw parts during a no-op deletion")
	}
	capturePath := "/api/gallery/" + f.event + "/capture"
	capturedResponse := request(http.MethodGet, capturePath)
	_ = capturedResponse.Body.Close()
	if capturedResponse.StatusCode != http.StatusOK {
		t.Fatalf("capture during no-op deletion returned %d", capturedResponse.StatusCode)
	}
	suppressedPayload := <-captured
	if err := lockedEvent.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if status := <-deleteDone; status != http.StatusNotFound {
		t.Fatalf("no-op deletion returned %d, want 404", status)
	}
	if parts := readParts(); len(parts) != 1 {
		t.Fatal("open stream did not restore parts after a no-op deletion")
	}
	capturedResponse = request(http.MethodGet, capturePath)
	_ = capturedResponse.Body.Close()
	if capturedResponse.StatusCode != http.StatusOK {
		t.Fatalf("capture after no-op deletion returned %d", capturedResponse.StatusCode)
	}
	restoredPayload := <-captured
	if reflect.DeepEqual(suppressedPayload, restoredPayload) {
		t.Fatal("the sent suppressed payload and restored payload produced the same stream snapshot")
	}
}

func TestApprovedOriginalOnlyGalleryDoesNotWaitForDisplayDuringPurge(t *testing.T) {
	f := newPhotoRetryFixture(t)
	if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO download_job(id,"eventId",quality,status,"createdAt","updatedAt") VALUES($1,$2,'ORIGINAL','READY',now(),now())`, ID(), f.event); err != nil {
		t.Fatal(err)
	}
	conn, release, err := f.app.lockArchivePrivacy(f.ctx, f.event)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { release() }()
	intent := ID()
	if _, err := conn.Exec(f.ctx, `INSERT INTO pixshar_archive_privacy(id,event_id,photo_ids) VALUES($1,$2,$3)`, intent, f.event, []string{ID()}); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(f.ctx, `INSERT INTO download_job(id,"eventId",quality,status,"createdAt","updatedAt") VALUES($1,$2,'DISPLAY','DEBOUNCING',now(),now())`, ID(), f.event); err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Services: func(*config.Env, *laravel.App) any { return f.app },
		Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
			r.Get("/gallery/{slug}/download", Guest(GuestArchives))
			r.Get("/gallery/{slug}/download/stream", Guest(ArchiveStream)).Timeout(0)
		}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": ""}))
	ctx, cancel := context.WithTimeout(f.ctx, 15*time.Second)
	defer cancel()
	guest := client.WithCookie(f.app.CookiePrefix+"gallery_"+f.event, f.app.galleryToken(f.event, 0)).WithContext(func(context.Context) context.Context { return ctx })
	path := "/api/gallery/" + f.event + "/download"
	guest.Get(path).AssertStatus(200).AssertJSONCount("variants.ORIGINAL.parts", 0)
	guest.Head(path + "/stream").AssertStatus(200)
	env := config.ReadEnv(".").With(map[string]string{"APP_ENV": "testing", "DATABASE_URL": ""})
	app, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return f.app }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Get("/gallery/{slug}/download/stream", Guest(ArchiveStream)).Timeout(0)
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	server := httptest.NewServer(app)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://pixshar-archive-test.localhost:"+port+path+"/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: f.app.CookiePrefix + "gallery_" + f.event, Value: f.app.galleryToken(f.event, 0)})
	stream, err := (&http.Client{Transport: transport}).Do(req)
	if err != nil || stream.StatusCode != http.StatusOK {
		t.Fatalf("open original-only stream failed: %v", err)
	}
	defer stream.Body.Close()
	scanner := bufio.NewScanner(stream.Body)
	readStatus := func() string {
		t.Helper()
		for scanner.Scan() {
			line := scanner.Text()
			if !strings.HasPrefix(line, "data: {") {
				continue
			}
			var value struct {
				Variants map[string]struct {
					Status string `json:"status"`
				} `json:"variants"`
			}
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &value); err != nil {
				t.Fatal(err)
			}
			return value.Variants["DISPLAY"].Status
		}
		t.Fatalf("original-only stream ended before an update: %v", scanner.Err())
		return ""
	}
	if status := readStatus(); status != "NONE" {
		t.Fatalf("deferred DISPLAY status = %s, want NONE", status)
	}
	if err := tx.Rollback(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(f.ctx, `DELETE FROM pixshar_archive_privacy WHERE id=$1`, intent); err != nil {
		t.Fatal(err)
	}
	release()
	release = func() {}
	if status := readStatus(); status != "DEBOUNCING" {
		t.Fatalf("retried DISPLAY status = %s, want DEBOUNCING", status)
	}
	guest.Get(path).AssertStatus(200)
	var created bool
	if err := f.app.DB.QueryRow(f.ctx, `SELECT EXISTS(SELECT 1 FROM download_job WHERE "eventId"=$1 AND quality='DISPLAY')`, f.event).Scan(&created); err != nil || !created {
		t.Fatalf("display job created after purge = %v, error %v", created, err)
	}
}
