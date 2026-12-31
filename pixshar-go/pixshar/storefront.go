package pixshar

import (
	"net/http"
	"strings"

	qrcode "github.com/skip2/go-qrcode"
	"go.laravel.com/inertia"
	"go.laravel.com/web"
)

func Storefront(r *web.Request) *web.Response {
	a := From(r)
	if !a.StorefrontEnabled {
		return web.Redirect("/admin")
	}
	return inertia.Render("Storefront", inertia.Props{"offers": AlbumCatalogue(), "supportEmail": a.SupportEmail, "privacyURL": a.PrivacyURL, "termsURL": a.TermsURL})
}

func Demo(r *web.Request) *web.Response {
	if !From(r).StorefrontEnabled {
		return problem(http.StatusNotFound, "Not found")
	}
	return inertia.Render("Demo")
}

func DemoQR(r *web.Request) *web.Response {
	if !From(r).StorefrontEnabled {
		return problem(http.StatusNotFound, "Not found")
	}
	png, err := qrcode.Encode(strings.TrimRight(From(r).Origin, "/")+"/demo", qrcode.Medium, 512)
	if err != nil {
		return failure(err)
	}
	return &web.Response{Status: http.StatusOK, Header: http.Header{"Content-Type": {"image/png"}, "Cache-Control": {"public, max-age=3600"}}, Body: png}
}
