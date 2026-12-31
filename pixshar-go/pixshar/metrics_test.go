package pixshar

import (
	"bytes"
	"net"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestApprovedRequestLatencyBucketsUseBoundedMethodLabels(t *testing.T) {
	a := &App{ops: metrics{counts: map[string]uint64{}}}
	a.measureRequest("GET", "/api/albums/{id}", 200, 100*time.Millisecond)
	a.measureRequest("GET", "/api/albums/{id}", 200, time.Second)
	a.measureRequest("arbitrary-client-method", "/api/albums/{id}", 200, 20*time.Millisecond)

	var out bytes.Buffer
	a.writeMetrics(&out)
	values := make(map[string]float64)
	for _, line := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) != 2 {
			t.Fatalf("invalid metrics line %q", line)
		}
		value, err := strconv.ParseFloat(fields[1], 64)
		if err != nil {
			t.Fatal(err)
		}
		values[fields[0]] = value
	}
	for metric, want := range map[string]float64{
		`pixshar_http_request_duration_seconds_bucket{method="GET",route="/api/albums/{id}",status_code="200",le="0.005"}`: 0,
		`pixshar_http_request_duration_seconds_bucket{method="GET",route="/api/albums/{id}",status_code="200",le="0.1"}`:   1,
		`pixshar_http_request_duration_seconds_bucket{method="GET",route="/api/albums/{id}",status_code="200",le="1"}`:     2,
		`pixshar_http_request_duration_seconds_bucket{method="GET",route="/api/albums/{id}",status_code="200",le="+Inf"}`:  2,
		`pixshar_http_request_duration_seconds_count{method="GET",route="/api/albums/{id}",status_code="200"}`:             2,
		`pixshar_http_requests_total{method="OTHER",route="/api/albums/{id}",status_code="200"}`:                           1,
	} {
		if got, ok := values[metric]; !ok || got != want {
			t.Errorf("%s = %v (present %v), want %v", metric, got, ok, want)
		}
	}
	for metric := range values {
		if strings.Contains(metric, "arbitrary-client-method") {
			t.Errorf("unbounded method in metric %q", metric)
		}
	}
}

type notifiedMetricsWriter struct {
	net.Conn
	started chan struct{}
}

func (w notifiedMetricsWriter) Write(data []byte) (int, error) {
	select {
	case w.started <- struct{}{}:
	default:
	}
	return w.Conn.Write(data)
}

func TestApprovedMetricsScrapeDoesNotBlockRequestAccounting(t *testing.T) {
	a := &App{ops: metrics{counts: map[string]uint64{}}}
	a.measureRequest("GET", "/api/albums/{id}", 200, time.Second)
	reader, writer := net.Pipe()
	defer reader.Close()
	defer writer.Close()
	started, finished := make(chan struct{}, 1), make(chan struct{})
	go func() {
		a.writeMetrics(notifiedMetricsWriter{Conn: writer, started: started})
		close(finished)
	}()
	<-started
	accounted := make(chan struct{})
	go func() {
		a.count(`pixshar_worker_jobs_total{job="photo",result="success"}`)
		close(accounted)
	}()
	select {
	case <-accounted:
	case <-time.After(time.Second):
		t.Error("request accounting remained blocked by an unread metrics response")
	}
	reader.Close()
	<-finished
	<-accounted
}
