package pixshar

import (
	"context"
	"errors"
	"net/url"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/config"
)

func purchaseFixture(t *testing.T) (*App, context.Context, string, string, string) {
	t.Helper()
	if os.Getenv("PIXSHAR_WORKER_TEST") != "1" {
		t.Skip("requires the disposable PostgreSQL worker fixture")
	}
	dsn, err := url.Parse(os.Getenv("DATABASE_URL"))
	if err != nil || dsn.Hostname() != "pixshar-ci.localhost" || dsn.Port() != "35432" || dsn.Path != "/pixshar_worker_check" {
		t.Fatal("requires the dedicated disposable worker database")
	}
	ctx := context.Background()
	app := New(config.ReadEnv("."))
	if app.initErr != nil {
		t.Fatal(app.initErr)
	}
	t.Cleanup(app.DB.Close)
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	owner, other, event := ID(), ID(), ID()
	t.Cleanup(func() {
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_object_cleanup WHERE left(key,length($1)+1)=$1||'/'`, event); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_staging_reservation WHERE event_id=$1`, event); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_album_activation WHERE purchase_id IN
			(SELECT id FROM pixshar_album_purchase WHERE event_id=$1 OR deleted_album_prefix=$1||'/')`, event); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM pixshar_album_purchase WHERE event_id=$1 OR deleted_album_prefix=$1||'/'`, event); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM event WHERE id=$1`, event); err != nil {
			t.Error(err)
		}
		if _, err := app.DB.Exec(ctx, `DELETE FROM "user" WHERE id=ANY($1)`, []string{owner, other}); err != nil {
			t.Error(err)
		}
	})
	for _, id := range []string{owner, other} {
		if _, err := app.DB.Exec(ctx, `INSERT INTO "user"(id,email,"updatedAt") VALUES($1,$2,now())`, id, id+"@example.com"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := app.DB.Exec(ctx, `INSERT INTO event(id,slug,name,"passwordHash",status,"createdById",native_entitlement_required,"updatedAt") VALUES($1,$1,'Wedding album','fixture','DRAFT',$2,true,now())`, event, owner); err != nil {
		t.Fatal(err)
	}
	return app, ctx, event, owner, other
}

func TestApprovedPurchaseSnapshotsUseOwnerAndCatalogue(t *testing.T) {
	app, ctx, event, owner, other := purchaseFixture(t)
	create := func(actor, offer string, version int) (string, error) {
		var id string
		err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
			var err error
			id, err = createAlbumPurchase(ctx, tx, event, actor, offer, version)
			return err
		})
		return id, err
	}
	if _, err := create(other, "5gb-90d", 1); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("another owner's purchase = %v, want no matching album", err)
	}
	if _, err := create(owner, "5gb-90d", 2); !errors.Is(err, errUnknownAlbumOffer) {
		t.Fatalf("unlisted offer version = %v, want unknown offer", err)
	}
	id, err := create(owner, "5gb-90d", 1)
	if err != nil {
		t.Fatal(err)
	}
	var snapshot AlbumOffer
	var paid bool
	if err := app.DB.QueryRow(ctx, `SELECT offer_id,offer_version,currency,gross_cents,original_bytes,term_days,paid_at IS NOT NULL FROM pixshar_album_purchase WHERE id=$1`, id).
		Scan(&snapshot.ID, &snapshot.Version, &snapshot.Currency, &snapshot.GrossCents, &snapshot.OriginalBytes, &snapshot.TermDays, &paid); err != nil {
		t.Fatal(err)
	}
	want := AlbumOffer{ID: "5gb-90d", Version: 1, Currency: "EUR", GrossCents: 2400, OriginalBytes: 5_000_000_000, TermDays: 90}
	if snapshot != want || paid {
		t.Fatalf("snapshot = %#v, paid = %v; want %#v, unpaid", snapshot, paid, want)
	}
	retried, err := create(owner, "5gb-90d", 1)
	if err != nil || retried != id {
		t.Fatalf("retried purchase = %q, %v; want %q", retried, err, id)
	}
	if _, err := create(owner, "25gb-365d", 1); !errors.Is(err, errAlbumPurchaseExists) {
		t.Fatalf("different purchase for the same album = %v, want conflict", err)
	}
}
