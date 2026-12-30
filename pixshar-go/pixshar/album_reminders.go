package pixshar

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *App) sendAlbumReminder(ctx context.Context) error {
	if a.Mail == nil {
		return pgx.ErrNoRows
	}
	token := ID()
	var purchase string
	var days int
	err := a.DB.QueryRow(ctx, `WITH next AS (
		SELECT r.purchase_id,r.days_before FROM pixshar_album_reminder r
		JOIN pixshar_album_purchase p ON p.id=r.purchase_id JOIN event e ON e.id=p.event_id
		JOIN "user" u ON u.id=e."createdById"
		WHERE r.sent_at IS NULL AND r.due_at<=clock_timestamp() AND r.next_attempt_at<=clock_timestamp()
		AND (r.lease_until IS NULL OR r.lease_until<=clock_timestamp())
		AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp() AND u."emailVerified"
		ORDER BY r.next_attempt_at,r.purchase_id,r.days_before FOR UPDATE OF r SKIP LOCKED LIMIT 1
		) UPDATE pixshar_album_reminder r SET claim=$1,lease_until=clock_timestamp()+interval '3 minutes',
		attempts=least(r.attempts+1,1000000) FROM next
		WHERE r.purchase_id=next.purchase_id AND r.days_before=next.days_before
		RETURNING r.purchase_id,r.days_before`, token).Scan(&purchase, &days)
	if err != nil {
		return err
	}
	var event, email string
	var expiry time.Time
	err = a.DB.QueryRow(ctx, `SELECT e.id,u.email,p.expires_at FROM pixshar_album_reminder r
		JOIN pixshar_album_purchase p ON p.id=r.purchase_id JOIN event e ON e.id=p.event_id
		JOIN "user" u ON u.id=e."createdById"
		WHERE r.purchase_id=$1 AND r.days_before=$2 AND r.claim=$3 AND r.lease_until>clock_timestamp()
		AND r.sent_at IS NULL AND p.expires_at>clock_timestamp() AND u."emailVerified"`, purchase, days, token).
		Scan(&event, &email, &expiry)
	if err == nil {
		link := a.Origin + "/admin/events/" + url.PathEscape(event)
		err = a.Mail.Send(ctx, MailMessage{
			To: email, Subject: "Dein Pixshar-Album läuft bald ab", Kind: "album-expiry", ActionURL: link,
			Text: fmt.Sprintf("Dein Pixshar-Album endet am %s. Bitte exportiere deine Bilder vorher. Nach Ablauf ist das Album nicht mehr zugänglich; aktive Medien und ZIP-Dateien werden innerhalb von sieben Tagen gelöscht.\n\n%s\n", expiry.UTC().Format("02.01.2006 15:04 UTC"), link),
		})
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		_, updateErr := a.DB.Exec(finish, `UPDATE pixshar_album_reminder SET claim=NULL,lease_until=NULL,
			next_attempt_at=clock_timestamp()+interval '15 minutes' WHERE purchase_id=$1 AND days_before=$2 AND claim=$3`, purchase, days, token)
		return errors.Join(err, updateErr)
	}
	tag, updateErr := a.DB.Exec(finish, `UPDATE pixshar_album_reminder SET sent_at=clock_timestamp(),claim=NULL,lease_until=NULL
		WHERE purchase_id=$1 AND days_before=$2 AND claim=$3 AND lease_until>clock_timestamp() AND sent_at IS NULL`, purchase, days, token)
	if updateErr != nil {
		return updateErr
	}
	if tag.RowsAffected() != 1 {
		return errors.New("reminder lease lost after mail delivery")
	}
	return nil
}
