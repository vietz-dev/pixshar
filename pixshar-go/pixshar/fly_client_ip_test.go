package pixshar

import (
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"
)

func TestApprovedFlyRateLimitIgnoresForgedForwardedFor(t *testing.T) {
	app := &App{FlyClientIP: true, limits: make(map[string]quota)}
	client := laraveltest.New(t, laravel.Options{
		Services: func(*config.Env, *laravel.App) any { return app },
		Routes: laravel.Routes{API: func(r *routing.Router, _ *config.Config) {
			r.Post("/auth/sign-in/email", func(*web.Request) *web.Response { return web.Text("ok") })
		}},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.TrustedProxies = []string{"*"}
			m.API.Append(web.MiddlewareFunc(AuthRateLimit))
		},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": ""}))
	for _, forwarded := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		client.WithHeader("Fly-Client-IP", "203.0.113.8").WithHeader("X-Forwarded-For", forwarded).
			Post("/api/auth/sign-in/email", nil).AssertStatus(200)
	}
	client.WithHeader("Fly-Client-IP", "203.0.113.8").WithHeader("X-Forwarded-For", "198.51.100.4").
		Post("/api/auth/sign-in/email", nil).AssertStatus(429)
	client.WithHeader("Fly-Client-IP", "203.0.113.9").WithHeader("X-Forwarded-For", "198.51.100.4").
		Post("/api/auth/sign-in/email", nil).AssertStatus(200)
}
