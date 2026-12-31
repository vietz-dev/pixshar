package pixshar

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestApprovedPrivateMetricsExposeReconciliationWithoutAlbumLabels(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	var before, missing int64
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM pixshar_album_purchase WHERE paid_at IS NOT NULL AND purge_completed_at IS NULL AND inventory_checked_at IS NULL`).Scan(&missing); err != nil {
		t.Fatal(err)
	}
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM pixshar_album_purchase WHERE inventory_blocked AND purge_completed_at IS NULL`).Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_blocked=true WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.metricsHandler())
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	client := localTestClient(t, server)
	response, err := client.Get("http://pixshar-telemetry.localhost:" + port + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(response.Body)
	response.Body.Close()
	if err != nil || response.StatusCode != http.StatusOK {
		t.Fatalf("metrics status %d, read error %v", response.StatusCode, err)
	}
	values := make(map[string]int64)
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		value, err := strconv.ParseInt(fields[1], 10, 64)
		if err == nil {
			values[fields[0]] = value
		}
	}
	if got := values["pixshar_album_inventory_blocked"]; got != before+1 {
		t.Errorf("blocked inventory = %d, want %d", got, before+1)
	}
	if got := values["pixshar_album_storage_samples_missing"]; got != missing {
		t.Errorf("unmeasured storage samples = %d, want %d", got, missing)
	}
	if _, ok := values["pixshar_album_storage_object_bytes"]; !ok {
		t.Error("measured storage subtotal is missing")
	}
	if got := values["pixshar_metrics_database_up"]; got != 1 {
		t.Errorf("database metrics availability = %d, want 1", got)
	}
	if strings.Contains(string(body), event) {
		t.Error("metrics expose the album identifier")
	}
}

func TestApprovedQueueAgeSurvivesRetryAndArchiveClaim(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, a, ctx, event)
	if _, err := a.DB.Exec(ctx, `UPDATE photo SET native_ready_at=now() WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE photo SET native_queue_entered_at=now()-interval '2 hours' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE photo SET status='PROCESSING' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE photo SET status='PENDING',native_ready_at=now()+interval '10 seconds' WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error { return a.scheduleArchives(ctx, tx, event, false) }); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE download_job SET native_queue_entered_at=now()-interval '2 hours' WHERE "eventId"=$1`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE download_job SET status='BUILDING' WHERE "eventId"=$1`, event); err != nil {
		t.Fatal(err)
	}
	if _, err := a.DB.Exec(ctx, `UPDATE download_job SET status='DEBOUNCING',"debounceUntil"=now()+interval '10 seconds',"updatedAt"=now() WHERE "eventId"=$1`, event); err != nil {
		t.Fatal(err)
	}
	body := a.databaseMetrics(ctx)
	values := make(map[string]int64)
	for _, line := range strings.Split(body, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			if value, err := strconv.ParseInt(fields[1], 10, 64); err == nil {
				values[fields[0]] = value
			}
		}
	}
	for _, metric := range []string{"pixshar_photo_queue_oldest_seconds", "pixshar_archive_queue_oldest_seconds"} {
		if got := values[metric]; got < 7200 {
			t.Errorf("%s = %d, want at least 7200 after retry", metric, got)
		}
	}
}

func TestApprovedUsageScrapeReusesBoundedDatabaseSnapshot(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	t.Cleanup(func() {
		if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	if err := recordUsage(ctx, a.DB, "download_link", ID(), event, 1); err != nil {
		t.Fatal(err)
	}
	first := a.databaseMetrics(ctx)
	if err := recordUsage(ctx, a.DB, "download_link", ID(), event, 1); err != nil {
		t.Fatal(err)
	}
	second := a.databaseMetrics(ctx)
	var links int
	if err := a.DB.QueryRow(ctx, `SELECT count(*) FROM pixshar_usage_fact WHERE kind='download_link' AND album_id=$1`, event).Scan(&links); err != nil || links != 2 {
		t.Fatalf("recorded links = %d, error %v; want 2", links, err)
	}
	readLinks := func(text string) int64 {
		t.Helper()
		for _, line := range strings.Split(text, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "pixshar_usage_download_links_retained" {
				value, err := strconv.ParseInt(fields[1], 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
		}
		t.Fatal("retained download-link gauge is missing")
		return 0
	}
	firstLinks, secondLinks := readLinks(first), readLinks(second)
	if firstLinks < 1 || secondLinks != firstLinks {
		t.Fatalf("cached retained links = %d then %d; want a present, unchanged gauge", firstLinks, secondLinks)
	}
	a.ops.databaseAt = time.Now().Add(-databaseMetricsRefresh)
	refreshed := readLinks(a.databaseMetrics(ctx))
	if refreshed != firstLinks+1 {
		t.Fatalf("refreshed retained links = %d, want %d", refreshed, firstLinks+1)
	}
}

func TestApprovedStorageMetricsDistinguishMissingFromMeasuredZero(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	read := func(text, name string) int64 {
		t.Helper()
		for _, line := range strings.Split(text, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == name {
				value, err := strconv.ParseInt(fields[1], 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
		}
		t.Fatalf("missing metric %s", name)
		return 0
	}
	before := a.databaseMetrics(ctx)
	if _, err := a.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_checked_at=now(),inventory_object_bytes=0 WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	after := (&App{DB: a.DB}).databaseMetrics(ctx)
	if got, want := read(after, "pixshar_album_storage_samples_missing"), read(before, "pixshar_album_storage_samples_missing")-1; got != want {
		t.Errorf("missing samples after measuring zero = %d, want %d", got, want)
	}
	if got, want := read(after, "pixshar_album_storage_object_bytes"), read(before, "pixshar_album_storage_object_bytes"); got != want {
		t.Errorf("measured zero changed subtotal from %d to %d", want, got)
	}
}

func TestApprovedCanceledScrapeDoesNotPoisonDatabaseSnapshot(t *testing.T) {
	a, ctx, _ := activePurchaseFixture(t)
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if got := a.databaseMetrics(canceled); !strings.Contains(got, "pixshar_metrics_database_up 0\n") {
		t.Fatalf("canceled scrape availability: %s", got)
	}
	if got := a.databaseMetrics(ctx); !strings.Contains(got, "pixshar_metrics_database_up 1\n") {
		t.Fatalf("healthy scrape after cancellation: %s", got)
	}
	pool, err := pgxpool.New(ctx, os.Getenv("DATABASE_URL"))
	if err != nil {
		t.Fatal(err)
	}
	pool.Close()
	unavailable := (&App{DB: pool}).databaseMetrics(ctx)
	if !strings.Contains(unavailable, "pixshar_metrics_database_up 0\n") {
		t.Fatalf("closed database availability: %s", unavailable)
	}
}

func TestApprovedRetainedUsageIsExposedAsPrunableGauges(t *testing.T) {
	a, ctx, event := activePurchaseFixture(t)
	source := ID()
	if err := recordUsage(ctx, a.DB, "download_link", source, event, 1); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, event); err != nil {
			t.Error(err)
		}
	})
	read := func(text string) int64 {
		t.Helper()
		for _, name := range []string{"orders", "activations", "uploads", "upload_bytes", "download_links", "expiries"} {
			metric := "pixshar_usage_" + name + "_retained"
			if !strings.Contains(text, "# TYPE "+metric+" gauge\n") {
				t.Errorf("missing gauge type for %s", metric)
			}
		}
		for _, line := range strings.Split(text, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 2 && fields[0] == "pixshar_usage_download_links_retained" {
				value, err := strconv.ParseInt(fields[1], 10, 64)
				if err != nil {
					t.Fatal(err)
				}
				return value
			}
		}
		t.Fatal("retained download-link gauge is missing")
		return 0
	}
	before := read(a.databaseMetrics(ctx))
	if _, err := a.DB.Exec(ctx, `DELETE FROM pixshar_usage_fact WHERE kind='download_link' AND source_id=$1`, source); err != nil {
		t.Fatal(err)
	}
	after := read((&App{DB: a.DB}).databaseMetrics(ctx))
	if after != before-1 {
		t.Fatalf("retained links after pruning = %d, want %d", after, before-1)
	}
}

func TestApprovedDatabaseTimeoutIsCachedUntilRefresh(t *testing.T) {
	a, ctx, _ := activePurchaseFixture(t)
	tx, err := a.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `LOCK TABLE photo IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(a.metricsHandler())
	defer server.Close()
	client := localTestClient(t, server)
	read := func() string {
		t.Helper()
		response, err := client.Get("http://pixshar-telemetry.localhost/metrics")
		if err != nil {
			t.Fatal(err)
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		if err != nil || response.StatusCode != http.StatusOK {
			t.Fatalf("metrics status %d, read error %v", response.StatusCode, err)
		}
		return string(body)
	}
	first := read()
	if !strings.Contains(first, "pixshar_metrics_database_up 0\n") {
		t.Fatalf("locked database availability: %s", first)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	second := read()
	if !strings.Contains(second, "pixshar_metrics_database_up 0\n") {
		t.Fatalf("cached timeout availability: %s", second)
	}
	a.ops.databaseMu.Lock()
	a.ops.databaseAt = time.Now().Add(-databaseMetricsRefresh)
	a.ops.databaseMu.Unlock()
	if refreshed := read(); !strings.Contains(refreshed, "pixshar_metrics_database_up 1\n") {
		t.Fatalf("availability after refresh: %s", refreshed)
	}
}
