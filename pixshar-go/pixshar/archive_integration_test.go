package pixshar

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"io"
	"os"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"go.laravel.com/config"
)

func TestMultipartArchiveAgainstFixture(t *testing.T) {
	if os.Getenv("PIXSHAR_TEST_MULTIPART") != "1" {
		t.Skip("requires the disposable MinIO rehearsal bucket")
	}
	env := config.ReadEnv(".")
	a := New(env)
	if a.Bucket != "pixshar-go-worker-check" {
		t.Fatal("requires the disposable pixshar-go-worker-check bucket")
	}
	if a.DB != nil {
		defer a.DB.Close()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	file, err := os.CreateTemp(t.TempDir(), "multipart-*.zip")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer := zip.NewWriter(file)
	member, err := writer.CreateHeader(&zip.FileHeader{Name: "fixture/synthetic/photo.jpg", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	content := bytes.Repeat([]byte{0x51, 0x21, 0x91, 0x8c}, (17<<20)/4)
	if _, err := member.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	info, err := file.Stat()
	if err != nil {
		t.Fatal(err)
	}
	key := "multipart-fixture/" + ID() + ".zip"
	if err := a.uploadArchive(ctx, file, key, info.Size()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		if _, err := a.S3.DeleteObject(cleanup, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &key}); err != nil {
			t.Error(err)
		}
	})
	object, err := a.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &key})
	if err != nil {
		t.Fatal(err)
	}
	defer object.Body.Close()
	archive, err := io.ReadAll(io.LimitReader(object.Body, info.Size()+1))
	if err != nil || int64(len(archive)) != info.Size() {
		t.Fatalf("unexpected archive download size %d: %v", len(archive), err)
	}
	result, err := zip.NewReader(bytes.NewReader(archive), info.Size())
	if err != nil {
		t.Fatal(err)
	}
	entry, err := result.Open("fixture/synthetic/photo.jpg")
	if err != nil {
		t.Fatal(err)
	}
	defer entry.Close()
	checksum := sha256.New()
	if _, err := io.Copy(checksum, entry); err != nil {
		t.Fatal(err)
	}
	expected := sha256.Sum256(content)
	if !bytes.Equal(checksum.Sum(nil), expected[:]) {
		t.Fatal("multipart ZIP changed the member bytes")
	}
}
