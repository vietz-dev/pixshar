package pixshar

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"sort"
	"strconv"
	"sync"
	"time"

	"go.laravel.com/web"
)

type metrics struct {
	mu         sync.Mutex
	counts     map[string]uint64
	histograms map[string]*requestHistogram
}

type requestHistogram struct {
	buckets []uint64
	count   uint64
	sum     float64
}

func (a *App) count(key string) {
	a.ops.mu.Lock()
	defer a.ops.mu.Unlock()
	a.ops.counts[key]++
}

var requestDurationBounds = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

func (a *App) Measure(r *web.Request, res *web.Response, elapsed time.Duration) {
	if route := r.Route().URI; route != "" {
		a.measureRequest(r.Method, route, res.Status, elapsed)
	}
}

func (a *App) measureRequest(method, route string, status int, elapsed time.Duration) {
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		method = "OTHER"
	}
	labels := fmt.Sprintf("method=%q,route=%q,status_code=%q", method, route, strconv.Itoa(status))
	a.ops.mu.Lock()
	defer a.ops.mu.Unlock()
	a.ops.counts["pixshar_http_requests_total{"+labels+"}"]++
	if a.ops.histograms == nil {
		a.ops.histograms = make(map[string]*requestHistogram)
	}
	histogram := a.ops.histograms[labels]
	if histogram == nil {
		histogram = &requestHistogram{buckets: make([]uint64, len(requestDurationBounds))}
		a.ops.histograms[labels] = histogram
	}
	histogram.count++
	histogram.sum += elapsed.Seconds()
	for i, bound := range requestDurationBounds {
		if elapsed.Seconds() <= bound {
			histogram.buckets[i]++
		}
	}
}

func (a *App) OpenMetrics() (*http.Server, error) {
	if a.MetricsPort == 0 {
		return nil, nil
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(a.MetricsHost, strconv.Itoa(a.MetricsPort)))
	if err != nil {
		return nil, err
	}
	server := &http.Server{Handler: a.metricsHandler(), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("Pixshar metrics: %v", err)
		}
	}()
	return server, nil
}

func (a *App) metricsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		a.writeMetrics(w)
		if a.DB == nil {
			fmt.Fprintln(w, "pixshar_metrics_database_up 0")
			return
		}
		databaseUp := 1
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		for _, entry := range []struct{ name, query string }{
			{"pixshar_native_pending_photos", `SELECT count(*) FROM photo WHERE status IN ('PENDING','PROCESSING')`},
			{"pixshar_native_pending_archives", `SELECT count(*) FROM download_job WHERE status IN ('DEBOUNCING','QUEUED','BUILDING')`},
			{"pixshar_photo_queue_oldest_seconds", `SELECT COALESCE(greatest(0,extract(epoch FROM now()-min(native_ready_at))),0)::bigint FROM photo WHERE status IN ('PENDING','PROCESSING') AND native_ready_at IS NOT NULL`},
			{"pixshar_archive_queue_oldest_seconds", `SELECT COALESCE(greatest(0,extract(epoch FROM now()-min(CASE WHEN status='DEBOUNCING' THEN COALESCE("debounceStartedAt","updatedAt") ELSE COALESCE("queuedAt","updatedAt") END))),0)::bigint FROM download_job WHERE status IN ('DEBOUNCING','QUEUED','BUILDING')`},
			{"pixshar_cleanup_lag_seconds", `SELECT COALESCE(greatest(0,extract(epoch FROM now()-min(scheduled_at))),0)::bigint FROM pixshar_object_cleanup`},
			{"pixshar_album_inventory_blocked", `SELECT count(*) FROM pixshar_album_purchase WHERE inventory_blocked AND purge_completed_at IS NULL`},
			{"pixshar_checkout_review_required", `SELECT count(*) FROM pixshar_checkout_payment WHERE review_required`},
			{"pixshar_albums_active", `SELECT count(*) FROM pixshar_album_purchase WHERE paid_at IS NOT NULL AND expires_at>clock_timestamp() AND purge_completed_at IS NULL`},
			{"pixshar_album_original_reserved_bytes", `SELECT COALESCE(sum(bytes),0)::bigint FROM pixshar_original_reservation`},
			{"pixshar_album_staging_reserved_bytes", `SELECT COALESCE(sum(bytes),0)::bigint FROM pixshar_staging_reservation`},
			{"pixshar_album_capacity_bytes", `SELECT COALESCE(sum(original_bytes),0)::bigint FROM pixshar_album_purchase WHERE paid_at IS NOT NULL AND expires_at>clock_timestamp() AND purge_completed_at IS NULL`},
			{"pixshar_album_storage_object_bytes", `SELECT COALESCE(sum(inventory_object_bytes),0)::bigint FROM pixshar_album_purchase WHERE purge_completed_at IS NULL`},
			{"pixshar_usage_orders_total", `SELECT COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE kind='order'`},
			{"pixshar_usage_activations_total", `SELECT COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE kind='activation'`},
			{"pixshar_usage_uploads_total", `SELECT count(*) FROM pixshar_usage_fact WHERE kind='upload_processed'`},
			{"pixshar_usage_upload_bytes_total", `SELECT COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE kind='upload_processed'`},
			{"pixshar_usage_download_links_total", `SELECT COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE kind='download_link'`},
			{"pixshar_usage_expiries_total", `SELECT COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact WHERE kind='expiry'`},
		} {
			var value int64
			if err := a.DB.QueryRow(ctx, entry.query).Scan(&value); err != nil {
				databaseUp = 0
			} else {
				fmt.Fprintf(w, "%s %d\n", entry.name, value)
			}
		}
		fmt.Fprintf(w, "pixshar_metrics_database_up %d\n", databaseUp)
	})
	return mux
}

func (a *App) writeMetrics(w io.Writer) {
	a.ops.mu.Lock()
	defer a.ops.mu.Unlock()
	keys := make([]string, 0, len(a.ops.counts))
	for key := range a.ops.counts {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		fmt.Fprintf(w, "%s %d\n", key, a.ops.counts[key])
	}
	if len(a.ops.histograms) == 0 {
		return
	}
	fmt.Fprintln(w, "# TYPE pixshar_http_request_duration_seconds histogram")
	keys = keys[:0]
	for labels := range a.ops.histograms {
		keys = append(keys, labels)
	}
	sort.Strings(keys)
	for _, labels := range keys {
		histogram := a.ops.histograms[labels]
		for i, bound := range requestDurationBounds {
			fmt.Fprintf(w, "pixshar_http_request_duration_seconds_bucket{%s,le=%q} %d\n", labels, strconv.FormatFloat(bound, 'f', -1, 64), histogram.buckets[i])
		}
		fmt.Fprintf(w, "pixshar_http_request_duration_seconds_bucket{%s,le=\"+Inf\"} %d\n", labels, histogram.count)
		fmt.Fprintf(w, "pixshar_http_request_duration_seconds_sum{%s} %g\n", labels, histogram.sum)
		fmt.Fprintf(w, "pixshar_http_request_duration_seconds_count{%s} %d\n", labels, histogram.count)
	}
}
