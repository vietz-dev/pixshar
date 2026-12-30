package pixshar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/jackc/pgx/v5"
)

func TestApprovedUploadRetriesReserveStagingAndBindPutSize(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	app.Bucket = "pixshar-upload-" + ID()
	if _, err := app.S3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &app.Bucket}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := app.purgeAllObjectVersions(context.Background(), event+"/"); err != nil {
			t.Error(err)
		}
		if _, err := app.S3.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: &app.Bucket}); err != nil {
			t.Error(err)
		}
	})
	if _, err := app.S3.PutBucketVersioning(ctx, &s3.PutBucketVersioningInput{Bucket: &app.Bucket,
		VersioningConfiguration: &types.VersioningConfiguration{Status: types.BucketVersioningStatusEnabled}}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("testdata/bell-100px.heic")
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	file := uploadFile{Name: "bell-100px.heic", Ext: "heic", ContentType: "image/heic", Size: int64(len(data)), Hash: hex.EncodeToString(digest[:])}
	guest := strings.Repeat("a", 64)
	start := func(actor, guest string) Object {
		var result Object
		err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			budget, err := lockAlbumUpload(ctx, tx, event)
			if err != nil {
				return err
			}
			result, err = app.initUpload(ctx, tx, event, actor, guest, "", file, budget)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first, retry := start("GUEST", guest), start("GUEST", guest)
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
	put := func(target Object, body []byte, condition bool) (int, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPut, target["uploadUrl"].(string), bytes.NewReader(body))
		if err != nil {
			return 0, err
		}
		req.Header.Set("Content-Type", file.ContentType)
		if condition {
			req.Header.Set("If-None-Match", "*")
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0, err
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		return res.StatusCode, err
	}
	putStatus := func(target Object, body []byte, condition bool) int {
		t.Helper()
		status, err := put(target, body, condition)
		if err != nil {
			t.Fatal(err)
		}
		return status
	}
	if first["singleUse"] != true || retry["singleUse"] != true {
		t.Fatal("paid upload grants did not require a single-use condition")
	}
	if status := putStatus(first, data, true); status != http.StatusOK {
		t.Fatalf("signed original PUT returned %d", status)
	}
	if status := putStatus(first, data, true); status != http.StatusPreconditionFailed {
		t.Fatalf("replayed signed PUT returned %d, want precondition failed", status)
	}
	if status := putStatus(retry, data, false); status >= 200 && status < 300 {
		t.Fatalf("signed PUT without its single-use condition returned %d", status)
	}
	oversized := append(bytes.Clone(data), 0)
	if status := putStatus(retry, oversized, true); status >= 200 && status < 300 {
		t.Fatalf("oversized signed PUT unexpectedly returned %d", status)
	}
	type putResult struct {
		status int
		err    error
	}
	results := make(chan putResult, 2)
	for range 2 {
		go func() {
			status, err := put(retry, data, true)
			results <- putResult{status, err}
		}()
	}
	statuses := make(map[int]int)
	for range 2 {
		result := <-results
		if result.err != nil {
			t.Fatal(result.err)
		}
		statuses[result.status]++
	}
	if statuses[http.StatusOK] != 1 || statuses[http.StatusPreconditionFailed]+statuses[http.StatusConflict] != 1 {
		t.Fatalf("concurrent signed PUT statuses = %v, want one success and one rejected replay", statuses)
	}
	candidate, err := app.completion(ctx, app.DB, event, photo, guest, first["uploadToken"].(string), false)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.verifyUpload(ctx, candidate, true); err != nil {
		t.Fatalf("valid uploaded original did not verify: %v", err)
	}
	ownerFirst, ownerRetry := start("ADMIN", ""), start("ADMIN", "")
	firstURL, err := url.Parse(ownerFirst["uploadUrl"].(string))
	if err != nil {
		t.Fatal(err)
	}
	retryURL, err := url.Parse(ownerRetry["uploadUrl"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if ownerFirst["id"] != photo || ownerRetry["id"] != photo || firstURL.Path == retryURL.Path {
		t.Fatal("owner retry did not issue a distinct staging grant for the same photo")
	}
	if err := app.DB.QueryRow(ctx, `SELECT count(*),sum(bytes) FROM pixshar_staging_reservation WHERE event_id=$1`, event).Scan(&stages, &stageBytes); err != nil {
		t.Fatal(err)
	}
	if stages != 4 || stageBytes != 4*file.Size {
		t.Fatalf("staging after owner retry = %d/%d, want four reservations", stages, stageBytes)
	}
	if status := putStatus(ownerRetry, data, true); status != http.StatusOK {
		t.Fatalf("owner retry PUT returned %d", status)
	}
	ownerCandidate, err := app.completion(ctx, app.DB, event, photo, "", "", false)
	if err != nil {
		t.Fatal(err)
	}
	if err := app.verifyUpload(ctx, ownerCandidate, false); err != nil {
		t.Fatalf("owner retry did not verify: %v", err)
	}
}
