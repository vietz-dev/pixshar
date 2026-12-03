package pixshar

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/aws/smithy-go"
	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

const maxPhotoBytes = 50 << 20

var imageTypes = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/heic": "heic", "image/heif": "heif"}

func validObjectKey(event, key string) bool {
	return event != "" && strings.HasPrefix(key, event+"/") && !strings.Contains(key, "/../")
}

func (a *App) getURL(ctx context.Context, key, name string) (string, error) {
	in := &s3.GetObjectInput{Bucket: &a.Bucket, Key: &key}
	if name != "" {
		in.ResponseContentDisposition = aws.String(fmt.Sprintf("attachment; filename=%q", name))
	}
	request, err := a.Browser.PresignGetObject(ctx, in, s3.WithPresignExpires(time.Hour))
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

func (a *App) putURL(ctx context.Context, key, contentType string, size int64) (string, error) {
	request, err := a.Browser.PresignPutObject(ctx, &s3.PutObjectInput{
		Bucket: &a.Bucket, Key: &key, ContentType: &contentType, ContentLength: &size,
	}, s3.WithPresignExpires(15*time.Minute))
	if err != nil {
		return "", err
	}
	return request.URL, nil
}

func (a *App) objectSize(ctx context.Context, key string) (int64, error) {
	result, err := a.S3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &a.Bucket, Key: &key})
	if err != nil {
		var api smithy.APIError
		if errors.As(err, &api) && (api.ErrorCode() == "NotFound" || api.ErrorCode() == "NoSuchKey") {
			return 0, nil
		}
		return 0, err
	}
	return aws.ToInt64(result.ContentLength), nil
}

type uploadFile struct {
	Name        string `json:"fileName"`
	Ext         string `json:"ext"`
	ContentType string `json:"contentType"`
	Hash        string `json:"fileHash"`
	Size        int64  `json:"size"`
}

func (f uploadFile) valid() bool {
	_, err := hex.DecodeString(f.Hash)
	return imageTypes[f.ContentType] != "" && f.Name != "" && textLength(f.Name) <= 255 && len(f.Ext) > 0 && len(f.Ext) <= 10 &&
		f.Size > 0 && f.Size <= maxPhotoBytes && len(f.Hash) == 64 && f.Hash == strings.ToLower(f.Hash) && err == nil
}

func InitUpload(actor string) func(*web.Request, string) *web.Response {
	return func(r *web.Request, id string) *web.Response {
		var input struct {
			Files        []uploadFile `json:"files"`
			Photographer string       `json:"photographerName"`
		}
		if r.JSONInto(&input) != nil || len(input.Files) < 1 || len(input.Files) > 200 || textLength(input.Photographer) > 100 {
			return problem(400, "Invalid upload metadata")
		}
		for _, file := range input.Files {
			if !file.valid() {
				return problem(400, "Invalid upload metadata")
			}
		}
		a := From(r)
		budget := 100
		if actor == "GUEST" {
			budget = 50
		}
		if a.take("upload:"+actor+":"+id, budget, time.Minute, false) > 0 {
			return problem(429, "Too many uploads. Please try again later.")
		}
		photos := make([]Object, 0, len(input.Files))
		for _, file := range input.Files {
			photo := ID()
			ext := imageTypes[file.ContentType]
			original := id + "/" + photo + "/original." + ext
			incoming := id + "/" + photo + "/incoming." + ext
			var status string
			var previous *int64
			err := a.DB.QueryRow(r, `INSERT INTO photo(id,"eventId","photographerName","originalKey","displayKey","thumbKey",
                "uploadedBy","fileHash",native_expected_size,native_upload_key,native_probe_at,"createdAt","updatedAt")
                VALUES ($1,$2,NULLIF($3,''),$4,'','',$5,$6,$7,$8,now()+interval '30 seconds',now(),now())
                ON CONFLICT ("eventId","fileHash") DO UPDATE SET
                status=CASE WHEN photo.status='FAILED' AND photo.native_expected_size=EXCLUDED.native_expected_size AND photo.native_upload_key IS NOT NULL THEN 'PENDING' ELSE photo.status END,
                native_ready_at=CASE WHEN photo.status='FAILED' THEN NULL ELSE photo.native_ready_at END,
                native_probe_at=CASE WHEN photo.status='FAILED' THEN now()+interval '30 seconds' ELSE photo.native_probe_at END,
                attempts=CASE WHEN photo.status='FAILED' THEN 0 ELSE photo.attempts END,
                "lastError"=CASE WHEN photo.status='FAILED' THEN NULL ELSE photo."lastError" END
                RETURNING id,status,COALESCE(native_upload_key,''),native_expected_size`,
				photo, id, strings.TrimSpace(input.Photographer), original, actor, file.Hash, file.Size, incoming).Scan(&photo, &status, &incoming, &previous)
			if err != nil {
				return failure(err)
			}
			if status == "PROCESSED" || status == "PROCESSING" {
				photos = append(photos, Object{"fileHash": file.Hash, "duplicate": true, "status": "DUPLICATE", "id": nil})
				continue
			}
			if previous == nil || *previous != file.Size || incoming != id+"/"+photo+"/incoming."+ext {
				return problem(409, "Existing upload has different metadata")
			}
			link, err := a.putURL(r, incoming, file.ContentType, file.Size)
			if err != nil {
				return failure(err)
			}
			photos = append(photos, Object{"fileHash": file.Hash, "duplicate": false, "status": "PENDING", "id": photo, "uploadUrl": link, "contentType": file.ContentType})
		}
		return jsonResponse(Object{"photos": photos})
	}
}

type photoSelection struct {
	IDs []string `json:"photoIds"`
}

func (s photoSelection) valid(limit int) bool {
	if len(s.IDs) == 0 || len(s.IDs) > limit {
		return false
	}
	for _, id := range s.IDs {
		if len(id) < 1 || len(id) > 64 {
			return false
		}
	}
	return true
}

func CompleteUpload(actor string) func(*web.Request, string) *web.Response {
	return func(r *web.Request, id string) *web.Response {
		var selection photoSelection
		if r.JSONInto(&selection) != nil || !selection.valid(200) {
			return problem(400, "Invalid photo IDs")
		}
		a := From(r)
		for _, photo := range selection.IDs {
			var key, status string
			var expected *int64
			err := a.DB.QueryRow(r, `SELECT COALESCE(native_upload_key,"originalKey"),status,native_expected_size
                FROM photo WHERE id=$1 AND "eventId"=$2 AND ($3='ADMIN' OR "uploadedBy"=$3)`, photo, id, actor).Scan(&key, &status, &expected)
			if errors.Is(err, pgx.ErrNoRows) {
				return problem(404, "Photo not found")
			}
			if err != nil {
				return failure(err)
			}
			if status != "PENDING" {
				continue
			}
			if !validObjectKey(id, key) {
				return problem(409, "Original has invalid object scope")
			}
			size, err := a.objectSize(r, key)
			if err != nil {
				return failure(err)
			}
			if size == 0 || size > maxPhotoBytes || (expected != nil && *expected != size) {
				return problem(409, "Original was not uploaded with the expected size")
			}
		}
		_, err := a.DB.Exec(r, `UPDATE photo SET native_ready_at=now() WHERE "eventId"=$1 AND id=ANY($2)
          AND ($3='ADMIN' OR "uploadedBy"=$3) AND status='PENDING' AND native_ready_at IS NULL`, id, selection.IDs, actor)
		if err != nil {
			return failure(err)
		}
		return jsonResponse(Object{"ok": true}).WithStatus(202)
	}
}

func counts(r *web.Request, id string) (Object, error) {
	return object(r, `SELECT jsonb_build_object('total',count(*),
        'pending',count(*) FILTER(WHERE status IN ('PENDING','PROCESSING')),
        'processed',count(*) FILTER(WHERE status='PROCESSED'),'failed',count(*) FILTER(WHERE status='FAILED'))
        FROM photo WHERE "eventId"=$1`, id)
}

func PhotoStatus(r *web.Request, id string) *web.Response {
	if response := throttle(r, "upload-status:"+id, 60); response != nil {
		return response
	}
	value, err := counts(r, id)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func safeFilename(name string) string {
	return strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, name)
}

func PhotoDownload(r *web.Request, id string) *web.Response {
	if response := throttle(r, "photo-download:"+id, 60); response != nil {
		return response
	}
	a := From(r)
	photo := r.PathValue("photo")
	var key, name string
	guest := r.PathValue("slug") != ""
	err := a.DB.QueryRow(r, `SELECT "originalKey",COALESCE(NULLIF("photographerName",''),'photo')
        FROM photo WHERE "eventId"=$1 AND id=$2 AND (NOT $3 OR status='PROCESSED')`, id, photo, guest).Scan(&key, &name)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Photo not found")
	}
	if err != nil {
		return failure(err)
	}
	if !validObjectKey(id, key) {
		return problem(404, "Photo not found")
	}
	url, err := a.getURL(r, key, safeFilename(name)+"-"+safeFilename(photo)+".jpg")
	if err != nil {
		return failure(err)
	}
	return jsonResponse(Object{"url": url})
}

func enqueueCleanup(ctx context.Context, tx pgx.Tx, key string, prefix bool, delay time.Duration) error {
	_, err := tx.Exec(ctx, `INSERT INTO pixshar_object_cleanup (key,prefix,scheduled_at) VALUES ($1,$2,now()+make_interval(secs=>$3))
        ON CONFLICT(key,prefix) DO UPDATE SET scheduled_at=greatest(pixshar_object_cleanup.scheduled_at,excluded.scheduled_at)`,
		key, prefix, delay.Seconds())
	return err
}

func (a *App) deletePrefix(ctx context.Context, key string) error {
	p := s3.NewListObjectsV2Paginator(a.S3, &s3.ListObjectsV2Input{Bucket: &a.Bucket, Prefix: &key})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return err
		}
		if len(page.Contents) == 0 {
			continue
		}
		ids := make([]types.ObjectIdentifier, 0, len(page.Contents))
		for _, object := range page.Contents {
			ids = append(ids, types.ObjectIdentifier{Key: object.Key})
		}
		deleted, err := a.S3.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &a.Bucket, Delete: &types.Delete{Objects: ids}})
		if err != nil {
			return err
		}
		if len(deleted.Errors) > 0 {
			return errors.New("S3 returned individual deletion errors")
		}
	}
	return nil
}

func (a *App) removePublished(ctx context.Context, keys []string) {
	for _, key := range keys {
		if _, err := a.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &key}); err != nil {
			continue
		}
		_, _ = a.DB.Exec(ctx, "DELETE FROM pixshar_object_cleanup WHERE key=$1 AND NOT prefix", key)
	}
}
