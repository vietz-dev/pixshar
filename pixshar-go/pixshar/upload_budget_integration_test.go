package pixshar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

func TestApprovedGuestRetriesReserveStagingAndBindPutSize(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	data, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	file := uploadFile{Name: "bell-100px.heic", Ext: "heic", ContentType: "image/heic", Size: int64(len(data)), Hash: hex.EncodeToString(digest[:])}
	guest := strings.Repeat("a", 64)
	start := func() Object {
		var result Object
		err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			var err error
			result, err = app.initUpload(ctx, tx, event, "GUEST", guest, "", file, true)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first, retry := start(), start()
	photo := first["id"].(string)
	if retry["id"] != photo || first["uploadToken"] == retry["uploadToken"] {
		t.Fatal("guest retry did not retain the photo and issue a distinct attempt")
	}
	var originals, stages int
	var originalBytes, stageBytes int64
	if err := app.DB.QueryRow(ctx, `SELECT count(*),sum(bytes) FROM pixshar_original_reservation WHERE event_id=$1`, event).Scan(&originals, &originalBytes); err != nil {
		t.Fatal(err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT count(*),sum(bytes) FROM pixshar_staging_reservation WHERE event_id=$1`, event).Scan(&stages, &stageBytes); err != nil {
		t.Fatal(err)
	}
	if originals != 1 || originalBytes != file.Size || stages != 2 || stageBytes != 2*file.Size {
		t.Fatalf("originals %d/%d, staging %d/%d; want one original and two staging grants", originals, originalBytes, stages, stageBytes)
	}
	rows, err := app.DB.Query(ctx, `SELECT object_key FROM pixshar_staging_reservation WHERE event_id=$1`, event)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, key := range keys {
			if _, err := app.S3.DeleteObject(context.Background(), &s3.DeleteObjectInput{Bucket: &app.Bucket, Key: aws.String(key)}); err != nil {
				t.Error(err)
			}
		}
	})
	put := func(target Object, body []byte) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target["uploadUrl"].(string), bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", file.ContentType)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		_, _ = io.Copy(io.Discard, res.Body)
		return res.StatusCode
	}
	if status := put(first, data); status != http.StatusOK {
		t.Fatalf("signed original PUT returned %d", status)
	}
	oversized := append(bytes.Clone(data), 0)
	if status := put(retry, oversized); status >= 200 && status < 300 {
		t.Fatalf("oversized signed PUT unexpectedly returned %d", status)
	}
	candidate, err := app.completion(ctx, app.DB, event, photo, guest, first["uploadToken"].(string), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.verifyUpload(ctx, candidate, true); err != nil {
		t.Fatalf("valid uploaded original did not verify: %v", err)
	}
}
