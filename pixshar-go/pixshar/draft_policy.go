package pixshar

import (
	_ "embed"

	"go.laravel.com/web"
)

//go:embed draft-cancellation-refund-policy.md
var draftRefundPolicy string

func DraftRefundPolicy(_ *web.Request, _ adminSession) *web.Response {
	return jsonResponse(Object{"policy": draftRefundPolicy})
}
