package pixshar

import (
	"context"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

func albumAccess(ctx context.Context, db rowQueryer, event string) (active, pending bool, err error) {
	err = db.QueryRow(ctx, `SELECT NOT e.native_entitlement_required OR
		COALESCE(p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp(),false),
		e.native_entitlement_required AND p.paid_at IS NULL
		FROM event e LEFT JOIN pixshar_album_purchase p ON p.event_id=e.id WHERE e.id=$1`, event).
		Scan(&active, &pending)
	return
}

func lockAlbumForMedia(ctx context.Context, tx pgx.Tx, event string) error {
	var required bool
	if err := tx.QueryRow(ctx, `SELECT native_entitlement_required FROM event WHERE id=$1 FOR UPDATE`, event).Scan(&required); err != nil {
		return err
	}
	if required {
		active, _, err := albumAccess(ctx, tx, event)
		if err != nil {
			return err
		}
		if !active {
			return errAlbumInactive
		}
	}
	return nil
}

func lockAlbumForUpload(ctx context.Context, tx pgx.Tx, event string) error {
	if err := lockAlbumForMedia(ctx, tx, event); err != nil {
		return err
	}
	var required bool
	if err := tx.QueryRow(ctx, `SELECT native_entitlement_required FROM event WHERE id=$1`, event).Scan(&required); err != nil {
		return err
	}
	if required {
		_, err := lockAlbumBudget(ctx, tx, event)
		return err
	}
	return nil
}

func OwnerActive(next func(*web.Request, string) *web.Response) web.Handler {
	return ownerActive(next, false)
}

func OwnerActiveHidden(next func(*web.Request, string) *web.Response) web.Handler {
	return ownerActive(next, true)
}

func ownerActive(next func(*web.Request, string) *web.Response, hidden bool) web.Handler {
	guard := Owner
	if hidden {
		guard = OwnerHidden
	}
	return guard(func(r *web.Request, event string) *web.Response {
		active, _, err := albumAccess(r, From(r).DB, event)
		if err != nil {
			return failure(err)
		}
		if !active {
			return problem(403, "Album is not active")
		}
		return next(r, event)
	})
}

func OwnerMutable(next func(*web.Request, string) *web.Response) web.Handler {
	return Owner(func(r *web.Request, event string) *web.Response {
		active, pending, err := albumAccess(r, From(r).DB, event)
		if err != nil {
			return failure(err)
		}
		if !active && !pending {
			return problem(403, "Album has expired")
		}
		return next(r, event)
	})
}
