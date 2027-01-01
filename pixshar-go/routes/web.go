package routes

import (
	"go.laravel.com/config"
	"go.laravel.com/inertia"
	"go.laravel.com/routing"
	"go.laravel.com/web"
	"pixshar-go/pixshar"
	"pixshar-go/resources"
)

func Web(r *routing.Router, _ *config.Config) {
	r.Get("/", pixshar.Storefront)
	r.Get("/demo", pixshar.Demo)
	r.Get("/demo/qr", pixshar.DemoQR)
	r.Get("/auth/login", page("Login", ""))
	r.Get("/auth/signup", page("Signup", ""))
	r.Get("/auth/verify-email", page("VerifyEmail", ""))
	r.Get("/auth/forgot-password", page("ForgotPassword", ""))
	r.Get("/auth/reset-password", page("ResetPassword", ""))
	r.Get("/admin", page("Events", ""))
	r.Get("/admin/tools", page("Tools", ""))
	r.Get("/admin/draft-refund-policy", page("DraftRefundPolicy", ""))
	r.Get("/admin/events/new", page("NewEvent", ""))
	r.Get("/admin/events/{id}", page("Event", "id"))
	r.Get("/admin/events/{id}/download", pixshar.OwnerActive(func(r *web.Request, id string) *web.Response {
		return inertia.Render("Downloads", inertia.Props{"routeParams": pixshar.Object{"id": id}})
	}))
	r.Get("/admin/events/{id}/preview", page("Gallery", "id"))
	r.Get("/gallery/{slug}", page("GalleryGate", "slug"))
	r.Get("/gallery/{slug}/view", page("Gallery", "slug"))
	r.Get("/gallery/{slug}/download", page("Downloads", "slug"))
}

func page(name, param string) web.Handler {
	return func(r *web.Request) *web.Response {
		if param == "" {
			return inertia.Render(name)
		}
		return inertia.Render(name, inertia.Props{"routeParams": pixshar.Object{param: r.PathValue(param)}})
	}
}

func Bare(r *routing.Router, _ *config.Config) {
	r.Get("/health", pixshar.Health)
	r.Get("/build/{path...}", resources.Asset)
	r.Get("/favicon.ico", resources.Favicon)
}
