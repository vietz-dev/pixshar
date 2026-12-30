package pixshar

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
)

func activateReminderFixture(t *testing.T) (*App, string, string, string) {
	t.Helper()
	app, ctx, event, purchase, admin, _ := pendingPurchaseFixture(t)
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		_, err := attestAlbumPayment(ctx, tx, purchase, admin, "invoice-"+purchase)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_reminder SET due_at=now()-interval '1 minute',next_attempt_at=now()-interval '1 minute'
		WHERE purchase_id=$1 AND days_before=30`, purchase); err != nil {
		t.Fatal(err)
	}
	return app, event, purchase, admin
}

func TestApprovedReminderDoesNotSendBeforeItsDueDate(t *testing.T) {
	app, ctx, _, purchase, admin, _ := pendingPurchaseFixture(t)
	if err := pgx.BeginFunc(ctx, app.DB, func(tx pgx.Tx) error {
		_, err := attestAlbumPayment(ctx, tx, purchase, admin, "invoice-"+purchase)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_reminder SET next_attempt_at=now()-interval '1 minute' WHERE purchase_id=$1 AND days_before=30`, purchase); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	app.Mail = outboxMailer{dir: dir}
	if err := app.sendAlbumReminder(ctx); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("early reminder delivery = %v, want no due reminder", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("early outbox entries = %d, %v; want none", len(entries), err)
	}
}

func TestApprovedReminderDeliveryIsLeasedAndRecorded(t *testing.T) {
	app, event, purchase, admin := activateReminderFixture(t)
	ctx := t.Context()
	dir := t.TempDir()
	app.Mail = outboxMailer{dir: dir}
	start := make(chan struct{})
	results := make([]error, 2)
	var wg sync.WaitGroup
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			results[i] = app.sendAlbumReminder(ctx)
		}(i)
	}
	close(start)
	wg.Wait()
	passed, empty := 0, 0
	for _, err := range results {
		if err == nil {
			passed++
		} else if errors.Is(err, pgx.ErrNoRows) {
			empty++
		} else {
			t.Fatalf("reminder delivery: %v", err)
		}
	}
	if passed != 1 || empty != 1 {
		t.Fatalf("concurrent reminder results = %v; want one delivery", results)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("outbox entries = %d, %v; want one", len(entries), err)
	}
	content, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var message MailMessage
	if err := json.Unmarshal(content, &message); err != nil {
		t.Fatal(err)
	}
	var email string
	if err := app.DB.QueryRow(ctx, `SELECT email FROM "user" WHERE id=$1`, admin).Scan(&email); err != nil {
		t.Fatal(err)
	}
	if message.To != email || message.Kind != "album-expiry" || message.ActionURL != app.Origin+"/admin/events/"+event {
		t.Fatal("reminder recipient, kind or owner link did not match the album owner")
	}
	var sent bool
	if err := app.DB.QueryRow(ctx, `SELECT sent_at IS NOT NULL FROM pixshar_album_reminder WHERE purchase_id=$1 AND days_before=30`, purchase).Scan(&sent); err != nil || !sent {
		t.Fatalf("reminder sent state = %v, %v", sent, err)
	}
}

func TestApprovedReminderRetriesMailFailure(t *testing.T) {
	app, _, purchase, _ := activateReminderFixture(t)
	ctx := t.Context()
	dir := t.TempDir()
	blocked := filepath.Join(dir, "not-a-directory")
	if err := os.WriteFile(blocked, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	app.Mail = outboxMailer{dir: blocked}
	if err := app.sendAlbumReminder(ctx); err == nil {
		t.Fatal("mail delivery to an unavailable outbox unexpectedly succeeded")
	}
	var attempts int
	var sent, scheduled bool
	if err := app.DB.QueryRow(ctx, `SELECT attempts,sent_at IS NOT NULL,next_attempt_at>now() FROM pixshar_album_reminder WHERE purchase_id=$1 AND days_before=30`, purchase).
		Scan(&attempts, &sent, &scheduled); err != nil || attempts != 1 || sent || !scheduled {
		t.Fatalf("after mail failure attempts = %d, sent = %v, retry scheduled = %v, error = %v", attempts, sent, scheduled, err)
	}
	if _, err := app.DB.Exec(ctx, `UPDATE pixshar_album_reminder SET next_attempt_at=now()-interval '1 minute' WHERE purchase_id=$1 AND days_before=30`, purchase); err != nil {
		t.Fatal(err)
	}
	app.Mail = outboxMailer{dir: filepath.Join(dir, "outbox")}
	if err := app.sendAlbumReminder(ctx); err != nil {
		t.Fatalf("retry after outbox recovery: %v", err)
	}
	if err := app.DB.QueryRow(ctx, `SELECT attempts,sent_at IS NOT NULL FROM pixshar_album_reminder WHERE purchase_id=$1 AND days_before=30`, purchase).
		Scan(&attempts, &sent); err != nil || attempts != 2 || !sent {
		t.Fatalf("after recovery attempts = %d, sent = %v, error = %v", attempts, sent, err)
	}
}
