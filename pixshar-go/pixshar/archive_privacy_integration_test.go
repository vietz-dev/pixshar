package pixshar

import (
	"bytes"
	"fmt"
	"net/http"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func TestApprovedArchivePrivacyReconcilesRolledBackPartialPurge(t *testing.T) {
	f := newPhotoRetryFixture(t)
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
		}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": ""}))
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
