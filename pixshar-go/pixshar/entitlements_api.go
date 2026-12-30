package pixshar

import (
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

func AlbumOffers(r *web.Request) *web.Response {
	return jsonResponse(AlbumCatalogue())
}

func CreateAlbumPurchase(r *web.Request, admin adminSession) *web.Response {
	a := From(r)
	if !a.HostedMode {
		return problem(404, "Not found")
	}
	if response := throttle(r, "purchase-create:"+admin.ID, 30); response != nil {
		return response
	}
	var input struct {
		OfferID string `json:"offerId"`
		Version int    `json:"version"`
	}
	if r.JSONInto(&input) != nil || len(input.OfferID) == 0 || len(input.OfferID) > 40 || input.Version < 1 {
		return problem(400, "Invalid offer")
	}
	var purchase string
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var err error
		purchase, err = createAlbumPurchase(r, tx, r.PathValue("id"), admin.ID, input.OfferID, input.Version)
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return problem(404, "Event not found")
	case errors.Is(err, errUnknownAlbumOffer):
		return problem(400, "Unknown offer")
	case errors.Is(err, errAlbumPurchaseExists):
		return problem(409, "Album already has a purchase")
	case err != nil:
		return failure(err)
	}
	return jsonResponse(Object{"id": purchase}).WithStatus(201)
}

func ActivateVerifiedAlbum(r *web.Request, admin adminSession) *web.Response {
	a := From(r)
	if !a.HostedMode || !a.PaidAlbumsEnabled || !a.ManualAlbumActivationEnabled {
		return problem(404, "Not found")
	}
	if response := throttle(r, "album-activation:"+admin.ID, 30); response != nil {
		return response
	}
	var input struct {
		Reference string `json:"reference"`
		Verified  bool   `json:"verified"`
	}
	if r.JSONInto(&input) != nil || !input.Verified {
		return problem(400, "Verified payment attestation is required")
	}
	var activated time.Time
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		var err error
		activated, err = attestAlbumPayment(r, tx, r.PathValue("id"), admin.ID, input.Reference)
		return err
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return problem(404, "Purchase not found")
	case errors.Is(err, errActivationForbidden):
		return problem(403, "Forbidden")
	case errors.Is(err, errInvalidPaymentRef):
		return problem(400, "Invalid payment reference")
	case errors.Is(err, errActivationConflict), errors.Is(err, errPaymentReference):
		return problem(409, "Payment activation conflicts with an existing record")
	case err != nil:
		return failure(err)
	}
	return jsonResponse(Object{"paidAt": activated})
}

func AlbumStorageInventory(r *web.Request, admin adminSession) *web.Response {
	value, err := object(r, `SELECT jsonb_build_object(
		'checkedAt',inventory_checked_at,'originalBytes',inventory_original_bytes,
		'objectVersionBytes',inventory_object_bytes,'multipartBytes',inventory_multipart_bytes,
		'driftCount',inventory_drift_count,'uploadBlocked',inventory_blocked)
		FROM pixshar_album_purchase WHERE id=$1`, r.PathValue("id"))
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Purchase not found")
	}
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func AlbumEntitlement(r *web.Request, event string) *web.Response {
	if !From(r).HostedMode {
		return problem(404, "Not found")
	}
	value, err := object(r, `SELECT jsonb_build_object(
		'id',id,'offerId',offer_id,'version',offer_version,'currency',currency,
		'grossCents',gross_cents,'originalBytes',original_bytes,'termDays',term_days,
		'usedOriginalBytes',COALESCE((SELECT sum(bytes) FROM pixshar_original_reservation WHERE event_id=$1),0),
		'uploadBlocked',inventory_blocked,'paymentHold',payment_hold_reason IS NOT NULL,'paidAt',paid_at,'expiresAt',expires_at)
		FROM pixshar_album_purchase WHERE event_id=$1`, event)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Album has no purchase")
	}
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}
