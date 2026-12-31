package bootstrap

import (
	"context"
	"html/template"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/postgres"
	"go.laravel.com/inertia"
	"go.laravel.com/middleware"
	"go.laravel.com/web"
	"pixshar-go/pixshar"
	"pixshar-go/resources"
	"pixshar-go/routes"
	"strings"
	"time"
)

func Options(env *config.Env, app *pixshar.App) laravel.Options {
	return laravel.Options{
		Env:      env,
		Commands: commands(),
		Routes:   laravel.Routes{Web: routes.Web, API: routes.API, Bare: routes.Bare, Health: "/up"},
		Drivers:  []db.Driver{postgres.Driver},
		Views:    resources.Views,
		ViewFuncs: func(context.Context) template.FuncMap {
			return template.FuncMap{
				"vite":             resources.ViteTags,
				"viteReactRefresh": func() template.HTML { return "" },
			}
		},
		Services: func(env *config.Env, _ *laravel.App) any {
			return app
		},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.TrustedProxies = env.List("PIXSHAR_TRUSTED_PROXIES")
			if app.FlyClientIP {
				m.TrustedHeaders = []string{"X-Forwarded-Proto"}
			}
			m.Remove(middleware.TrimStrings{}, middleware.ConvertEmptyStrings{}, middleware.ValidateCSRFToken{})
			// Pixshar validates these signed cookies itself; Laravel would discard them as undecipherable.
			m.Web.Replace(middleware.EncryptCookies{Except: app.OwnerSessionCookieNames()})
			m.API.Append(web.MiddlewareFunc(pixshar.AuthRateLimit))
			m.Global.Append(web.MiddlewareFunc(func(r *web.Request, next web.Next) *web.Response {
				start := time.Now()
				var response *web.Response
				if r.Is("/_workflow/resume", "/broadcasting/auth", "/metrics") {
					response = web.Abort(404)
				} else if rejected := pixshar.ValidateRawRequest(r); rejected != nil {
					response = rejected
				} else {
					response = next(r)
				}
				response.WithHeader("X-Frame-Options", "DENY").
					WithHeader("Referrer-Policy", "strict-origin-when-cross-origin").
					WithHeader("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
				if app.Secure {
					response.WithHeader("Strict-Transport-Security", "max-age=31536000")
				}
				app.Measure(r, response, time.Since(start))
				return response
			}))
			m.Web.Append(inertia.Middleware{
				ErrorPage: "Error",
				Version:   resources.ViteVersion,
				Share: func(r *web.Request) (inertia.Props, error) {
					primary := strings.FieldsFunc(r.Header.Get("Accept-Language"), func(c rune) bool { return c == ',' || c == ';' || c == '-' })
					locale := "en"
					if len(primary) > 0 && strings.EqualFold(strings.TrimSpace(primary[0]), "de") {
						locale = "de"
					}
					return inertia.Props{"locale": locale, "hostedMode": app.HostedMode, "appOrigin": app.Origin, "testCheckout": app.HostedMode && app.PaidAlbumsEnabled && app.StripeTestCheckoutEnabled}, nil
				},
			})
		},
	}
}
