package pixshar

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
)

var (
	errUnknownAlbumOffer   = errors.New("unknown album offer")
	errAlbumPurchaseExists = errors.New("album already has a different purchase")
)

// createAlbumPurchase snapshots the server catalogue while holding the album row.
// A purchase is deliberately not activated by this operation.
func createAlbumPurchase(ctx context.Context, tx pgx.Tx, event, owner, offerID string, version int) (string, error) {
	var owned string
	if err := tx.QueryRow(ctx, `SELECT id FROM event WHERE id=$1 AND "createdById"=$2 AND native_entitlement_required FOR UPDATE`, event, owner).Scan(&owned); err != nil {
		return "", err
	}
	var id, existingOffer string
	var existingVersion int
	err := tx.QueryRow(ctx, `SELECT id,offer_id,offer_version FROM pixshar_album_purchase WHERE event_id=$1`, event).
		Scan(&id, &existingOffer, &existingVersion)
	if err == nil {
		if existingOffer == offerID && existingVersion == version {
			return id, nil
		}
		return "", errAlbumPurchaseExists
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	offer, ok := albumOffer(offerID, version)
	if !ok {
		return "", errUnknownAlbumOffer
	}
	id = ID()
	_, err = tx.Exec(ctx, `INSERT INTO pixshar_album_purchase
		(id,event_id,offer_id,offer_version,currency,gross_cents,original_bytes,term_days)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
		id, event, offer.ID, offer.Version, offer.Currency, offer.GrossCents, offer.OriginalBytes, offer.TermDays)
	if err != nil {
		return "", err
	}
	return id, nil
}
