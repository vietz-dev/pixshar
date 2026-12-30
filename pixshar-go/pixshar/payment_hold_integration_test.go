package pixshar

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestApprovedPaymentHoldsBlockUploadsWithoutRemovingMedia(t *testing.T) {
	for _, reason := range []string{"failed", "refunded", "disputed"} {
		t.Run(reason, func(t *testing.T) {
			app, ctx, event := activePurchaseFixture(t)
			photo := pendingReservationPhoto(t, app, ctx, event)
			if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_ready_at=now() WHERE id=$1`, photo); err != nil {
				t.Fatal(err)
			}
			if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=$2 WHERE event_id=$1`, event, reason); err != nil {
				t.Fatal(err)
			}
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); !errors.Is(err, errPaymentHold) {
				t.Fatalf("%s upload admission = %v, want payment hold", reason, err)
			}
			if _, err := app.claimPhoto(ctx); !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("%s photo claim = %v, want no eligible work", reason, err)
			}
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); err != nil {
				t.Fatalf("%s media access = %v", reason, err)
			}
			active, pending, err := albumAccess(ctx, app.DB, event)
			var photos int
			if queryErr := app.DB.QueryRow(ctx, `SELECT count(*) FROM photo WHERE id=$1 AND "eventId"=$2`, photo, event).Scan(&photos); queryErr != nil {
				t.Fatal(queryErr)
			}
			if err != nil || !active || pending || photos != 1 {
				t.Fatalf("%s media access: active=%v pending=%v photos=%d error=%v", reason, active, pending, photos, err)
			}
			if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET payment_hold_reason=NULL WHERE event_id=$1`, event); err != nil {
				t.Fatal(err)
			}
			if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForUpload(ctx, tx, event) }); err != nil {
				t.Fatalf("upload after hold removal = %v", err)
			}
			claim, err := app.claimPhoto(ctx)
			if err != nil || claim.ID != photo {
				t.Fatalf("photo after hold removal = %#v, error = %v", claim, err)
			}
		})
	}
}
