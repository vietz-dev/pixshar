package pixshar

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log"
	"os"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

var errInvalidThumb = errors.New("invalid thumbnail")

func BackfillStatus(r *web.Request, _ adminSession) *web.Response {
	value, err := object(r, `SELECT jsonb_build_object('total',count(*),
        'missing',count(*) FILTER(WHERE "placeholderDataUrl" IS NULL)) FROM photo WHERE status='PROCESSED'`)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func Backfill(r *web.Request, _ adminSession) *web.Response {
	a := From(r)
	connection, err := a.DB.Acquire(r)
	if err != nil {
		return failure(err)
	}
	var locked bool
	if err := connection.QueryRow(r, "SELECT pg_try_advisory_lock(651839402)").Scan(&locked); err != nil {
		connection.Release()
		return failure(err)
	}
	if !locked {
		connection.Release()
		return problem(409, "Backfill already running")
	}
	stream := web.EventStream{WithoutEndEvent: true, Stream: func(send func(web.Event) error) error {
		defer func() { connection.Hijack().Close(context.Background()) }()
		var total int
		if err := connection.QueryRow(r, `SELECT count(*) FROM photo WHERE status='PROCESSED'
            AND "placeholderDataUrl" IS NULL AND "thumbKey"<>''`).Scan(&total); err != nil {
			return err
		}
		done := 0
		emit := func(final bool) error {
			data := Object{"total": total, "processed": done}
			if final {
				data["done"] = true
			}
			return send(web.Event{Name: "message", Data: data})
		}
		if err := emit(false); err != nil {
			return err
		}
		after := ""
		for done < total {
			rows, err := connection.Query(r, `SELECT id,"eventId","thumbKey" FROM photo WHERE status='PROCESSED'
                AND "placeholderDataUrl" IS NULL AND "thumbKey"<>'' AND id>$1 ORDER BY id LIMIT 10`, after)
			if err != nil {
				return err
			}
			type thumb struct{ ID, Event, Key string }
			batch, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (thumb, error) {
				var item thumb
				err := row.Scan(&item.ID, &item.Event, &item.Key)
				return item, err
			})
			if err != nil {
				return err
			}
			if len(batch) == 0 {
				break
			}
			for _, item := range batch {
				if err := a.backfillPhoto(r, item.ID, item.Event, item.Key); err != nil {
					log.Printf("Pixshar backfill skipped image: %v", err)
				}
				done++
				after = item.ID
			}
			if err := emit(false); err != nil {
				return err
			}
		}
		return emit(true)
	}}
	return stream.Response().WithHeader("Cache-Control", "private, no-store")
}

func (a *App) backfillPhoto(r *web.Request, id, event, key string) error {
	if !validPhotoObjectKey(event, id, key) {
		return errInvalidThumb
	}
	input, err := os.CreateTemp("", "pixshar-backfill-")
	if err != nil {
		return err
	}
	defer os.Remove(input.Name())
	defer input.Close()
	response, err := a.S3.GetObject(r, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &key})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	const maxThumb = 4 << 20
	count, err := io.Copy(input, io.LimitReader(response.Body, maxThumb+1))
	if err != nil {
		return err
	}
	if count > maxThumb {
		return errInvalidThumb
	}
	ctx, cancel := context.WithTimeout(r, 10*time.Second)
	defer cancel()
	kind, err := a.inspectPhoto(ctx, input.Name())
	if err != nil {
		return err
	}
	bytes, err := a.imageCommand(ctx, kind+":"+input.Name()+"[0]", "-strip", "-resize", "20x20>", "-quality", "45", "jpeg:-")
	if err != nil {
		return err
	}
	_, err = a.DB.Exec(r, `UPDATE photo SET "placeholderDataUrl"=$3 WHERE id=$1 AND "thumbKey"=$2 AND "placeholderDataUrl" IS NULL`,
		id, key, "data:image/jpeg;base64,"+base64.StdEncoding.EncodeToString(bytes))
	return err
}
