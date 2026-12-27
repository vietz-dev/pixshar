package pixshar

import (
	"bytes"
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"go.laravel.com/config"
)

type photoRetryFixture struct {
	app      *App
	ctx      context.Context
	event    string
	original []byte
}

func newPhotoRetryFixture(t *testing.T) *photoRetryFixture {
	t.Helper()
	if os.Getenv("PIXSHAR_WORKER_TEST") != "1" {
		t.Skip("requires the disposable PostgreSQL and S3 worker fixture")
	}
	db, dbErr := url.Parse(os.Getenv("DATABASE_URL"))
	storage, storageErr := url.Parse(os.Getenv("S3_ENDPOINT"))
	local := func(host string) bool {
		return host == "host.docker.internal" || host == "127.0.0.1" || host == "pixshar-ci.localhost"
	}
	if dbErr != nil || storageErr != nil || db.Path != "/pixshar_worker_check" ||
		!local(db.Hostname()) || db.Port() != "35432" || storage.Scheme != "http" ||
		!local(storage.Hostname()) || storage.Port() != "39000" {
		t.Fatal("requires the dedicated disposable worker fixture")
	}
	tool := os.Getenv("PIXSHAR_TEST_MAGICK")
	if tool == "" {
		t.Fatal("requires an ImageMagick runtime")
	}
	ctx := context.Background()
	app := New(config.ReadEnv("."))
	if err := app.Check(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.DB.Close)
	app.Tool = tool
	app.Bucket = "pixshar-test-" + ID()
	if _, err := app.S3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &app.Bucket}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		paginator := s3.NewListObjectsV2Paginator(app.S3, &s3.ListObjectsV2Input{Bucket: &app.Bucket})
		var keys []*string
		for paginator.HasMorePages() {
			page, err := paginator.NextPage(ctx)
			if err != nil {
				t.Error(err)
				return
			}
			for _, object := range page.Contents {
				keys = append(keys, object.Key)
			}
		}
		for _, key := range keys {
			if _, err := app.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: key}); err != nil {
				t.Error(err)
			}
		}
		if _, err := app.S3.DeleteBucket(ctx, &s3.DeleteBucketInput{Bucket: &app.Bucket}); err != nil {
			t.Error(err)
		}
	})
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	user, event := ID(), ID()
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM event WHERE id=$1`, event); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM "user" WHERE id=$1`, user); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.DB.Exec(ctx, `INSERT INTO "user"(id,email,"updatedAt") VALUES($1,$2,now())`, user, user+"@example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `INSERT INTO event(id,slug,name,"passwordHash",status,"createdById","updatedAt") VALUES($1,$2,'Photo test','fixture','READY',$3,now())`, event, event, user); err != nil {
		t.Fatal(err)
	}
	original, err := os.ReadFile(filepath.Join("testdata", "bell-60mp.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	return &photoRetryFixture{app: app, ctx: ctx, event: event, original: original}
}

func (f *photoRetryFixture) addPhoto(t *testing.T) (string, string) {
	t.Helper()
	photo := ID()
	key := originalKey(f.event, photo, "jpg")
	if _, err := f.app.DB.Exec(f.ctx, `INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,native_ready_at,"updatedAt") VALUES($1,$2,$3,'','','PENDING',now(),now())`, photo, f.event, key); err != nil {
		t.Fatal(err)
	}
	return photo, key
}

func (f *photoRetryFixture) put(t *testing.T, key string, data []byte) {
	t.Helper()
	if _, err := f.app.S3.PutObject(f.ctx, &s3.PutObjectInput{Bucket: &f.app.Bucket, Key: &key, Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data))), ContentType: aws.String("image/jpeg")}); err != nil {
		t.Fatal(err)
	}
}

func (f *photoRetryFixture) expectStatus(t *testing.T, photo, want string) {
	t.Helper()
	var status string
	if err := f.app.DB.QueryRow(f.ctx, `SELECT status FROM photo WHERE id=$1`, photo).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != want {
		t.Fatalf("photo status = %s, want %s", status, want)
	}
}

func (f *photoRetryFixture) retry(t *testing.T, photo string) {
	t.Helper()
	if _, err := f.app.DB.Exec(f.ctx, `UPDATE photo SET native_ready_at=now() WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatal(fmt.Errorf("retry the real photo: %w", err))
	}
	f.expectStatus(t, photo, "PROCESSED")
}

func TestApprovedTransientConverterStartFailureRetriesPhoto(t *testing.T) {
	f := newPhotoRetryFixture(t)
	photo, key := f.addPhoto(t)
	f.put(t, key, f.original)
	tool := f.app.Tool
	f.app.Tool = filepath.Join(t.TempDir(), "unavailable-converter")
	if err := f.app.workPhoto(f.ctx); err == nil {
		t.Fatal("expected the unavailable converter to fail")
	}
	f.expectStatus(t, photo, "PENDING")
	f.app.Tool = tool
	f.retry(t, photo)
}

func TestApprovedStorageReadFailureRetriesPhoto(t *testing.T) {
	f := newPhotoRetryFixture(t)
	photo, key := f.addPhoto(t)
	if err := f.app.workPhoto(f.ctx); err == nil {
		t.Fatal("expected the missing original to fail")
	}
	f.expectStatus(t, photo, "PENDING")
	f.put(t, key, f.original)
	f.retry(t, photo)
}

func TestApprovedTruncatedPhotoFailsFinally(t *testing.T) {
	f := newPhotoRetryFixture(t)
	photo, key := f.addPhoto(t)
	f.put(t, key, f.original[:8])
	if err := f.app.workPhoto(f.ctx); err == nil {
		t.Fatal("expected a truncated photo to fail")
	}
	f.expectStatus(t, photo, "FAILED")
}

func TestApprovedDamagedPhotoFailsFinally(t *testing.T) {
	f := newPhotoRetryFixture(t)
	photo, key := f.addPhoto(t)
	f.put(t, key, f.original[:1000000])
	if err := f.app.workPhoto(f.ctx); err == nil {
		t.Fatal("expected a damaged photo to fail")
	}
	f.expectStatus(t, photo, "FAILED")
}

func TestApprovedCorruptSupportedFormatsFailFinally(t *testing.T) {
	for _, format := range []string{"png", "webp", "heic"} {
		t.Run(format, func(t *testing.T) {
			// An older pending photo can be reclaimed before the next format's photo.
			f := newPhotoRetryFixture(t)
			file := filepath.Join("testdata", "bell-100px.heic")
			if format != "heic" {
				file = filepath.Join(t.TempDir(), "photo."+format)
				if _, err := f.app.imageCommand(f.ctx, "jpg:testdata/bell-48mp.jpg", "-resize", "100x100", file); err != nil {
					t.Fatalf("convert real photo to %s: %v", format, err)
				}
			}
			kind, err := f.app.inspectPhoto(f.ctx, file)
			if err != nil || kind != format {
				t.Fatalf("fixture format = %q, want %q; inspection error: %v", kind, format, err)
			}
			data, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if len(data) <= 100 {
				t.Fatal("fixture is too small to truncate to 100 bytes")
			}
			photo, key := f.addPhoto(t)
			f.put(t, key, data[:100])
			if err := f.app.workPhoto(f.ctx); err == nil {
				t.Fatal("expected truncated image to fail")
			}
			f.expectStatus(t, photo, "FAILED")
		})
	}
}

func TestApprovedPhotoAxisLimitFailsFinally(t *testing.T) {
	f := newPhotoRetryFixture(t)
	data := append([]byte(nil), f.original...)
	frame := bytes.Index(data, []byte{0xff, 0xc0})
	if frame < 0 {
		frame = bytes.Index(data, []byte{0xff, 0xc2})
	}
	if frame < 0 || frame+8 >= len(data) {
		t.Fatal("real JPEG fixture has no frame header")
	}
	data[frame+7], data[frame+8] = 0x3e, 0x81 // 16001 pixels in the frame header.
	photo, key := f.addPhoto(t)
	f.put(t, key, data)
	if err := f.app.workPhoto(f.ctx); err == nil {
		t.Fatal("expected an image wider than 16000 pixels to fail")
	}
	f.expectStatus(t, photo, "FAILED")
}

func TestApprovedMidPayloadPngFailsFinally(t *testing.T) {
	f := newPhotoRetryFixture(t)
	file := filepath.Join(t.TempDir(), "photo.png")
	if _, err := f.app.imageCommand(f.ctx, "jpg:testdata/bell-48mp.jpg", "-resize", "800x800", "-strip", file); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data = data[:len(data)*3/4]
	if err := os.WriteFile(file, data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.app.inspectPhoto(f.ctx, file); err != nil {
		t.Fatalf("corrupted payload should pass header inspection: %v", err)
	}
	photo, key := f.addPhoto(t)
	f.put(t, key, data)
	if err := f.app.workPhoto(f.ctx); err == nil {
		t.Fatal("expected the corrupt payload to fail")
	}
	f.expectStatus(t, photo, "FAILED")
}

func TestApprovedPaddedJpegRemainsProcessable(t *testing.T) {
	f := newPhotoRetryFixture(t)
	frame := bytes.Index(f.original, []byte{0xff, 0xc0})
	if frame < 0 {
		frame = bytes.Index(f.original, []byte{0xff, 0xc2})
	}
	if frame < 0 {
		t.Fatal("real JPEG fixture has no frame header")
	}
	data := append([]byte(nil), f.original[:frame]...)
	data = append(data, 0x78, 0x79)
	data = append(data, f.original[frame:]...)
	photo, key := f.addPhoto(t)
	f.put(t, key, data)
	if err := f.app.workPhoto(f.ctx); err != nil {
		t.Fatalf("process a valid padded JPEG: %v", err)
	}
	f.expectStatus(t, photo, "PROCESSED")
}
