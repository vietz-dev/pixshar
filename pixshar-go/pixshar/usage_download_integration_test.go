package pixshar

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
)

func TestApprovedUsageCountsIssuedPhotoDownloadLinks(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	t.Cleanup(func() {
		if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	a.Bucket = "pixshar-usage-" + ID()
	if _, err := a.S3.CreateBucket(ctx, &s3.CreateBucketInput{Bucket: &a.Bucket}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := a.purgeAllObjectVersions(context.Background(), event+"/"); err != nil {
			t.Error(err)
		}
		if _, err := a.S3.DeleteBucket(context.Background(), &s3.DeleteBucketInput{Bucket: &a.Bucket}); err != nil {
			t.Error(err)
		}
	})
	photo := pendingReservationPhoto(t, a, ctx, event)
	key := originalKey(event, photo, "jpg")
	data, err := os.ReadFile("testdata/bell-48mp.jpg")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &key, Body: bytes.NewReader(data), ContentLength: aws.Int64(int64(len(data)))}); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE photo SET status='PROCESSED' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	var owner string
	if err := a.DB.QueryRow(ctx, `SELECT "createdById" FROM event WHERE id=$1`, event).Scan(&owner); err != nil {
		t.Fatal(err)
	}
	token := ID()
	if _, err := a.DB.Exec(ctx, `INSERT INTO session(id,"userId",token,"expiresAt","updatedAt") VALUES($1,$2,$3,now()+interval '1 day',now())`, ID(), owner, token); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := a.DB.Exec(ctx, `DELETE FROM session WHERE token=$1`, token); err != nil {
			t.Error(err)
		}
	})
	env := config.ReadEnv(".").With(map[string]string{"APP_ENV": "testing", "DATABASE_URL": ""})
	application, err := laravel.New(laravel.Options{Env: env, Services: func(*config.Env, *laravel.App) any { return a }, Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
		r.Get("/events/{id}/photos/{photo}/download", OwnerActive(PhotoDownload))
	}}})
	if err != nil {
		t.Fatal(err)
	}
	defer application.Close()
	server := httptest.NewServer(application)
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	base := "http://pixshar-usage.localhost:" + port
	for range 2 {
		req, err := http.NewRequest(http.MethodGet, base+"/api/events/"+event+"/photos/"+photo+"/download", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(&http.Cookie{Name: a.identityName("session_token"), Value: token + "." + a.mac(token, base64.StdEncoding)})
		response, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		var body struct {
			URL string `json:"url"`
		}
		decodeErr := json.NewDecoder(response.Body).Decode(&body)
		response.Body.Close()
		if response.StatusCode != http.StatusOK || decodeErr != nil || body.URL == "" {
			t.Fatalf("download response: status %d, URL present %v, decode error %v", response.StatusCode, body.URL != "", decodeErr)
		}
	}
	var links int64
	if err := a.DB.QueryRow(ctx, `SELECT COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE album_id=$1 AND kind='download_link'`, event).Scan(&links); err != nil {
		t.Fatal(err)
	}
	if links != 2 {
		t.Fatalf("issued links = %d, want 2; no download completion is implied", links)
	}
}
