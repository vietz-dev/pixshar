package pixshar

import (
	"context"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	"go.laravel.com/web"
)

type metrics struct {
	mu      sync.Mutex
	counts  map[string]uint64
	seconds map[string]float64
}

func (a *App) count(key string) {
	a.ops.mu.Lock()
	defer a.ops.mu.Unlock()
	a.ops.counts[key]++
}

func (a *App) Measure(r *web.Request, res *web.Response, elapsed time.Duration) {
	if route := r.Route().URI; route != "" {
		labels := fmt.Sprintf("{method=%q,route=%q,status_code=%q}", r.Method, route, strconv.Itoa(res.Status))
		a.ops.mu.Lock()
		defer a.ops.mu.Unlock()
		a.ops.counts["pixshar_http_requests_total"+labels]++
		a.ops.seconds["pixshar_http_request_duration_seconds_sum"+labels] += elapsed.Seconds()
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
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) })
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		a.writeMetrics(w)
		if a.DB == nil {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()
		for _, entry := range []struct{ name, query string }{
			{"pixshar_native_pending_photos", `SELECT count(*) FROM photo WHERE status IN ('PENDING','PROCESSING')`},
			{"pixshar_native_pending_archives", `SELECT count(*) FROM download_job WHERE status IN ('DEBOUNCING','QUEUED','BUILDING')`},
		} {
			var value int64
			if err := a.DB.QueryRow(ctx, entry.query).Scan(&value); err == nil {
				fmt.Fprintf(w, "%s %d\n", entry.name, value)
			}
		}
	})
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	go func() {
		if err := server.Serve(listener); err != nil && err != http.ErrServerClosed {
			log.Printf("Pixshar metrics: %v", err)
		}
	}()
	return server, nil
}

func (a *App) writeMetrics(w io.Writer) {
	a.ops.mu.Lock()
	defer a.ops.mu.Unlock()
	for key, count := range a.ops.counts {
		fmt.Fprintf(w, "%s %d\n", key, count)
	}
	for key, seconds := range a.ops.seconds {
		fmt.Fprintf(w, "%s %g\n", key, seconds)
	}
}
