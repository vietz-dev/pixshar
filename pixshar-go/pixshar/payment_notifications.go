package pixshar

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
)

func (a *App) sendPaymentNotification(ctx context.Context) error {
	if a.Mail == nil {
		return pgx.ErrNoRows
	}
	claim := ID()
	var payment, kind string
	err := a.DB.QueryRow(ctx, `WITH next AS (
		SELECT n.payment_id,n.kind FROM pixshar_payment_notification n
		JOIN pixshar_checkout_payment p ON p.id=n.payment_id
		JOIN pixshar_album_purchase a ON a.id=p.purchase_id JOIN event e ON e.id=a.event_id
		JOIN "user" u ON u.id=e."createdById"
		WHERE n.kind='paid' AND p.status='paid' AND n.sent_at IS NULL AND n.next_attempt_at<=clock_timestamp()
		AND (n.lease_until IS NULL OR n.lease_until<=clock_timestamp()) AND u."emailVerified"
		ORDER BY n.next_attempt_at,n.payment_id FOR UPDATE OF n SKIP LOCKED LIMIT 1
	) UPDATE pixshar_payment_notification n SET claim=$1,lease_until=clock_timestamp()+interval '3 minutes',
		attempts=least(n.attempts+1,1000000) FROM next
		WHERE n.payment_id=next.payment_id AND n.kind=next.kind RETURNING n.payment_id,n.kind`, claim).Scan(&payment, &kind)
	if err != nil {
		return err
	}
	var email, album string
	err = a.DB.QueryRow(ctx, `SELECT u.email,e.id FROM pixshar_payment_notification n
		JOIN pixshar_checkout_payment p ON p.id=n.payment_id JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		JOIN event e ON e.id=a.event_id JOIN "user" u ON u.id=e."createdById"
		WHERE n.payment_id=$1 AND n.kind=$2 AND n.claim=$3 AND n.lease_until>clock_timestamp() AND n.sent_at IS NULL AND p.status='paid' AND u."emailVerified"`, payment, kind, claim).Scan(&email, &album)
	if err == nil {
		link := a.Origin + "/admin/events/" + url.PathEscape(album)
		err = a.Mail.Send(ctx, MailMessage{To: email, Subject: "Deine Pixshar-Zahlung", Kind: "payment-paid", ActionURL: link,
			Text: "Deine Zahlung wurde bestätigt. Dein Album findest du hier:\n\n" + link + "\n"})
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err != nil {
		_, updateErr := a.DB.Exec(finish, `UPDATE pixshar_payment_notification SET claim=NULL,lease_until=NULL,
			next_attempt_at=clock_timestamp()+interval '15 minutes' WHERE payment_id=$1 AND kind=$2 AND claim=$3`, payment, kind, claim)
		return errors.Join(err, updateErr)
	}
	tag, err := a.DB.Exec(finish, `UPDATE pixshar_payment_notification SET sent_at=clock_timestamp(),claim=NULL,lease_until=NULL
		WHERE payment_id=$1 AND kind=$2 AND claim=$3 AND lease_until>clock_timestamp() AND sent_at IS NULL`, payment, kind, claim)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("payment notification lease lost after mail delivery")
	}
	return nil
}
