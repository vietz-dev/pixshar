package pixshar

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func localTestClient(t *testing.T, server *httptest.Server) *http.Client {
	t.Helper()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport}
}

func TestApprovedRequestMetricsUseRoutePatternsNotAlbumIdentifiers(t *testing.T) {
	a := New(config.NewEnv(map[string]string{}))
	env := config.NewEnv(map[string]string{"APP_ENV": "testing"})
	application, err := laravel.New(laravel.Options{
		Env:      env,
		Services: func(*config.Env, *laravel.App) any { return a },
		Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
			r.Get("/albums/{id}", func(*web.Request) *web.Response { return jsonResponse(Object{"ok": true}) })
		}},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.Global.Append(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
				start := time.Now()
				response := next(r)
				a.Measure(r, response, time.Since(start))
				return response
			}))
		},
	})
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
	client := localTestClient(t, server)
	album := ID()
	response, err := client.Get("http://pixshar-telemetry.localhost:" + port + "/api/albums/" + album)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("album status = %d, want 200", response.StatusCode)
	}
	missing := ID()
	response, err = client.Get("http://pixshar-telemetry.localhost:" + port + "/api/missing/" + missing)
	if err != nil {
		t.Fatal(err)
	}
	io.Copy(io.Discard, response.Body)
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing route status = %d, want 404", response.StatusCode)
	}
	var out bytes.Buffer
	a.writeMetrics(&out)
	if strings.Contains(out.String(), album) || strings.Contains(out.String(), missing) {
		t.Fatal("request metrics expose the album identifier")
	}
	want := `pixshar_http_requests_total{method="GET",route="/api/albums/{id}",status_code="200"} 1`
	for _, line := range strings.Split(out.String(), "\n") {
		if line == want {
			return
		}
	}
	t.Fatalf("route-pattern request count missing from %s", out.String())
}
