package pixshar

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func activePurchaseFixture(t *testing.T) (*App, context.Context, string) {
	t.Helper()
	app, ctx, event, owner, _ := purchaseFixture(t)
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		_, err := createAlbumPurchase(ctx, tx, event, owner, "5gb-90d", 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_purchase SET paid_at=statement_timestamp(),
		expires_at=statement_timestamp()+interval '2160 hours' WHERE event_id=$1`, event); err != nil {
		t.Fatal(err)
	}
	return app, ctx, event
}

func pendingReservationPhoto(t *testing.T, app *App, ctx context.Context, event string) string {
	t.Helper()
	id := ID()
	if _, err := app.DB.Exec(ctx, `INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,"updatedAt")
		VALUES($1,$2,$3,'','','PENDING',now())`, id, event, originalKey(event, id, "jpg")); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestApprovedOriginalQuotaSerializesConcurrentReservations(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	const size int64 = 50_000_000
	photos := make([]string, 101)
	for i := range photos {
		photos[i] = pendingReservationPhoto(t, app, ctx, event)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		for _, photo := range photos[:99] {
			if err := reserveOriginal(ctx, tx, event, photo, size); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
				return reserveOriginal(ctx, tx, event, photos[99+i], size)
			})
		}(i)
	}
	close(start)
	wg.Wait()
	winner, loser := -1, -1
	for i, err := range results {
		if err == nil {
			winner = i
		} else if errors.Is(err, errAlbumQuotaFull) {
			loser = i
		} else {
			t.Fatalf("concurrent reservation %d: %v", i, err)
		}
	}
	if winner < 0 || loser < 0 {
		t.Fatalf("concurrent results = %v, want one success and one full-quota rejection", results)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		return reserveOriginal(ctx, tx, event, photos[99+winner], size)
	}); err != nil {
		t.Fatalf("retry of reserved photo: %v", err)
	}
	if _, err := app.DB.Exec(ctx, `DELETE FROM photo WHERE id=$1`, photos[0]); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		return reserveOriginal(ctx, tx, event, photos[99+loser], size)
	}); err != nil {
		t.Fatalf("reservation after deletion: %v", err)
	}
	var used int64
	if err := app.DB.QueryRow(ctx, `SELECT sum(bytes) FROM pixshar_original_reservation WHERE event_id=$1`, event).Scan(&used); err != nil || used != 5_000_000_000 {
		t.Fatalf("reserved bytes = %d, %v; want 5000000000", used, err)
	}
}

func TestApprovedStagingQuotaCountsEachDistinctRetry(t *testing.T) {
	app, ctx, event := activePurchaseFixture(t)
	photo := pendingReservationPhoto(t, app, ctx, event)
	const size int64 = 50_000_000
	until := time.Now().Add(16 * time.Minute)
	key := func(i int) string { return stagingKey(event, photo, "jpg", fmt.Sprintf("%064x", i)) }
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		if err := reserveOriginal(ctx, tx, event, photo, size); err != nil {
			return err
		}
		for i := 0; i < 100; i++ {
			if err := reserveStaging(ctx, tx, event, photo, key(i), size, until); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		return reserveStaging(ctx, tx, event, photo, key(100), size, until)
	}); !errors.Is(err, errAlbumStagingFull) {
		t.Fatalf("101st staging attempt = %v, want staging full", err)
	}
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		return reserveStaging(ctx, tx, event, photo, key(0), size, until.Add(time.Minute))
	}); err != nil {
		t.Fatalf("existing staging grant retry: %v", err)
	}
	var count int
	var used int64
	if err := app.DB.QueryRow(ctx, `SELECT count(*),sum(bytes) FROM pixshar_staging_reservation WHERE event_id=$1`, event).Scan(&count, &used); err != nil || count != 100 || used != 5_000_000_000 {
		t.Fatalf("staging count = %d, bytes = %d, error = %v; want 100 and 5000000000", count, used, err)
	}
}
