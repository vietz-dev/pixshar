package pixshar

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestApprovedExpiryStopsAccessAndNewWorkerClaims(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	if _, err := app.DB.Exec(ctx, `UPDATE photo SET native_ready_at=now() WHERE id=$1`, photo); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return app.scheduleArchives(ctx, tx, event, false) }); err != nil {
		t.Fatal(err)
	}
	job := archiveJob{Event: event, Token: ID()}
	if err := app.DB.QueryRow(ctx, `UPDATE download_job SET status='BUILDING',native_claim=$2,native_lease_until=now()+interval '2 minutes'
		WHERE "eventId"=$1 AND quality='DISPLAY' RETURNING id,native_revision`, event, job.Token).Scan(&job.ID, &job.Revision); err != nil {
		t.Fatal(err)
	}
	active, pending, err := albumAccess(ctx, app.DB, event)
	if err != nil || !active || pending {
		t.Fatalf("paid album access = active %v, pending %v, error %v", active, pending, err)
	}
	if _, err := app.DB.Exec(ctx, `WITH target AS (SELECT clock_timestamp()-interval '1 minute' AS expiry)
		UPDATE pixshar_album_purchase SET paid_at=target.expiry-interval '2160 hours',expires_at=target.expiry FROM target WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	active, pending, err = albumAccess(ctx, app.DB, event)
	if err != nil || active || pending {
		t.Fatalf("expired album access = active %v, pending %v, error %v", active, pending, err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error { return lockAlbumForMedia(ctx, tx, event) }); !errors.Is(err, errAlbumInactive) {
		t.Fatalf("expired media transaction = %v, want inactive", err)
	}
	if _, err := app.claimPhoto(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expired photo claim = %v, want no eligible work", err)
	}
	if active, err := app.renewArchiveLease(ctx, job, true); err != nil || active {
		t.Fatalf("expired archive renewal = %v, %v; want rejected", active, err)
	}
}
