package pixshar

import (
	"errors"
	"testing"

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
