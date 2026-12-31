package pixshar

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

func TestApprovedUsageRecordsProcessedUploadOnce(t *testing.T) {
	fixture := newPhotoRetryFixture(t)
	t.Cleanup(func() {
		if _, err := fixture.app.DB.Exec(fixture.ctx, `DELETE FROM pixshar_usage_fact WHERE album_id=$1`, fixture.event); err != nil {
			t.Error(err)
		}
	})
	photo, key := fixture.addPhoto(t)
	fixture.put(t, key, fixture.original)
	if err := fixture.app.workPhoto(fixture.ctx); err != nil {
		t.Fatal(err)
	}
	fixture.expectStatus(t, photo, "PROCESSED")
	if err := fixture.app.workPhoto(fixture.ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("second worker claim = %v, want no pending photo", err)
	}
	var count int
	var bytes int64
	if err := fixture.app.DB.QueryRow(fixture.ctx, `SELECT count(*),COALESCE(sum(units),0)::bigint FROM pixshar_usage_fact
		WHERE album_id=$1 AND kind='upload_processed'`, fixture.event).Scan(&count, &bytes); err != nil {
		t.Fatal(err)
	}
	if count != 1 || bytes != int64(len(fixture.original)) {
		t.Fatalf("processed upload facts = %d, bytes = %d, want 1 and %d", count, bytes, len(fixture.original))
	}
}

func TestApprovedSupersededPhotoIsNotCountedAsSuccess(t *testing.T) {
	fixture := newPhotoRetryFixture(t)
	photo, key := fixture.addPhoto(t)
	fixture.put(t, key, fixture.original)
	ctx, cancel := context.WithTimeout(fixture.ctx, 30*time.Second)
	defer cancel()
	tx, err := fixture.app.DB.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(ctx, `SELECT id FROM event WHERE id=$1 FOR UPDATE`, fixture.event); err != nil {
		t.Fatal(err)
	}
	finished := make(chan struct{})
	var workErr error
	go func() {
		workErr = fixture.app.workPhoto(ctx)
		close(finished)
	}()
	defer func() {
		cancel()
		_ = tx.Rollback(context.Background())
		<-finished
	}()
	for {
		var processing bool
		if err := fixture.app.DB.QueryRow(ctx, `SELECT status='PROCESSING' FROM photo WHERE id=$1`, photo).Scan(&processing); err != nil {
			t.Fatal(err)
		}
		if processing {
			break
		}
		select {
		case <-finished:
			t.Fatalf("worker finished before claiming photo: %v", workErr)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		default:
		}
	}
	if _, err := fixture.app.DB.Exec(ctx, `UPDATE photo SET native_claim=$2 WHERE id=$1`, photo, ID()); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	<-finished
	if workErr != nil {
		t.Fatal(workErr)
	}
	var out bytes.Buffer
	fixture.app.writeMetrics(&out)
	if !strings.Contains(out.String(), `pixshar_worker_jobs_total{job="photo",result="superseded"} 1`) || strings.Contains(out.String(), `pixshar_worker_jobs_total{job="photo",result="success"}`) {
		t.Fatalf("lost claim outcomes: %s", out.String())
	}
}
