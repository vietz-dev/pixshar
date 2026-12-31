package pixshar

import (
	"context"
	"errors"
	"fmt"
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
		JOIN pixshar_checkout_payment p ON p.id=n.payment_id JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		WHERE n.kind=p.status AND n.sent_at IS NULL AND n.next_attempt_at<=clock_timestamp()
		AND (n.kind<>'paid' OR COALESCE(a.payment_hold_reason,'') NOT IN ('refunded','disputed'))
		AND (n.kind NOT IN ('failed','cancelled') OR (a.paid_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM pixshar_checkout_payment newer WHERE newer.purchase_id=p.purchase_id
			AND (newer.created_at,newer.id)>(p.created_at,p.id))))
		AND (n.lease_until IS NULL OR n.lease_until<=clock_timestamp())
		ORDER BY n.next_attempt_at,n.payment_id FOR UPDATE OF n SKIP LOCKED LIMIT 1
	) UPDATE pixshar_payment_notification n SET claim=$1,lease_until=clock_timestamp()+interval '3 minutes',
		attempts=least(n.attempts+1,1000000) FROM next
		WHERE n.payment_id=next.payment_id AND n.kind=next.kind RETURNING n.payment_id,n.kind`, claim).Scan(&payment, &kind)
	if err != nil {
		return err
	}
	var email, taxBasis, reference string
	var album *string
	var expiry *time.Time
	var cents int
	var bytes int64
	err = a.DB.QueryRow(ctx, `SELECT p.buyer_email,a.event_id,CASE WHEN activation.reference IS NOT NULL THEN a.expires_at END,
		p.gross_cents,a.original_bytes,p.tax_basis,COALESCE(p.provider_payment_id,'')
		FROM pixshar_payment_notification n JOIN pixshar_checkout_payment p ON p.id=n.payment_id
		JOIN pixshar_album_purchase a ON a.id=p.purchase_id
		LEFT JOIN pixshar_album_activation activation ON activation.purchase_id=a.id AND activation.method='stripe'
			AND activation.reference=p.provider_payment_id AND activation.activated_at=a.paid_at
		JOIN "user" u ON u.id=p.buyer_user_id AND lower(u.email)=lower(p.buyer_email) AND u."emailVerified"
		WHERE n.payment_id=$1 AND n.kind=$2 AND n.claim=$3 AND n.lease_until>clock_timestamp() AND n.sent_at IS NULL AND p.status=$2
		AND (n.kind<>'paid' OR COALESCE(a.payment_hold_reason,'') NOT IN ('refunded','disputed'))
		AND (n.kind NOT IN ('failed','cancelled') OR (a.paid_at IS NULL AND NOT EXISTS (
			SELECT 1 FROM pixshar_checkout_payment newer WHERE newer.purchase_id=p.purchase_id
			AND (newer.created_at,newer.id)>(p.created_at,p.id))))`, payment, kind, claim).
		Scan(&email, &album, &expiry, &cents, &bytes, &taxBasis, &reference)
	if errors.Is(err, pgx.ErrNoRows) {
		err = errors.New("payment notification recipient or order unavailable")
	}
	if err == nil && kind == "paid" && reference == "" {
		err = errors.New("payment notification lacks a payment reference")
	}
	if err == nil {
		link := a.Origin + "/admin"
		var intro string
		switch kind {
		case "paid":
			intro = "Deine Zahlung wurde bestätigt."
		case "failed":
			intro = "Deine Zahlung konnte nicht abgeschlossen werden."
		case "cancelled":
			intro = "Dein Zahlungsvorgang wurde abgebrochen oder ist abgelaufen."
		case "refunded":
			intro = "Deine Zahlung wurde erstattet."
		case "disputed":
			intro = "Deine Zahlung wurde angefochten."
		default:
			err = errors.New("unsupported payment notification")
		}
		text := fmt.Sprintf("%s\nBetrag: %d,%02d EUR\nSpeicher: %d GB\nSteuergrundlage: %s\n", intro, cents/100, cents%100, bytes/1_000_000_000, taxBasis)
		if reference != "" {
			text += "Zahlungsreferenz: " + reference + "\n"
		}
		if kind == "paid" {
			if expiry != nil {
				text += "Laufzeit endet: " + expiry.UTC().Format("02.01.2006 15:04 UTC") + "\n"
			} else {
				text += "Die Aktivierung wird geprüft.\n"
			}
		}
		if album != nil {
			link = a.Origin + "/admin/events/" + url.PathEscape(*album)
		} else {
			text += "Das Album ist nicht mehr verfügbar.\n"
		}
		if err == nil {
			err = a.Mail.Send(ctx, MailMessage{To: email, Subject: "Deine Pixshar-Zahlung", Kind: "payment-" + kind, ActionURL: link, Text: text + "\n" + link + "\n"})
		}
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
