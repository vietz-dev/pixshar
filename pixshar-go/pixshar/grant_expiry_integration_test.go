package pixshar

import (
	"errors"
	"net/url"
	"strconv"
	"testing"
	"time"
)

func TestApprovedSignedGrantsAreBoundedByAlbumExpiry(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	var expiry time.Time
	setExpiry := func(offset string) {
		t.Helper()
		if err := app.DB.QueryRow(ctx, `WITH target AS (SELECT clock_timestamp()+$2::interval AS expiry)
			UPDATE pixshar_album_purchase SET paid_at=target.expiry-interval '2160 hours',expires_at=target.expiry
			FROM target WHERE event_id=$1 RETURNING expires_at`, event, offset).Scan(&expiry); err != nil {
			t.Fatal(err)
		}
	}
	setExpiry("5 minutes")
	key := event + "/photo/original.jpg"
	read, err := app.getURL(ctx, event, key, "")
	if err != nil {
		t.Fatal(err)
	}
	lifetime, err := albumGrantLifetime(ctx, app.DB, event, putLifetime)
	if err != nil {
		t.Fatal(err)
	}
	write, _, err := app.putURL(ctx, key, "image/jpeg", 1024, lifetime)
	if err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{read, write} {
		link, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		signed, err := time.Parse("20060102T150405Z", link.Query().Get("X-Amz-Date"))
		if err != nil {
			t.Fatal(err)
		}
		seconds, err := strconv.Atoi(link.Query().Get("X-Amz-Expires"))
		if err != nil {
			t.Fatal(err)
		}
		if seconds <= 0 || signed.Add(time.Duration(seconds)*time.Second).After(expiry) {
			t.Fatalf("signed grant ends at %v, album expires at %v", signed.Add(time.Duration(seconds)*time.Second), expiry)
		}
	}
	setExpiry("-1 minute")
	if _, err := app.getURL(ctx, event, key, ""); !errors.Is(err, errAlbumInactive) {
		t.Fatalf("expired read grant = %v, want inactive album", err)
	}
	if _, err := albumGrantLifetime(ctx, app.DB, event, putLifetime); !errors.Is(err, errAlbumInactive) {
		t.Fatalf("expired write grant = %v, want inactive album", err)
	}
}
