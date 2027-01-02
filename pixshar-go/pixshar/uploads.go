package pixshar

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"net/url"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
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
const putLifetime = 15 * time.Minute

// Upload starts per minute, counted in each web process.
const (
	ownerUploadStarts = 100
	albumUploadStarts = 500
	guestUploadStarts = 50
)

var uploadIDPattern = regexp.MustCompile("^[a-z0-9-]{1,64}$")

var imageTypes = map[string]string{"image/jpeg": "jpg", "image/png": "png", "image/webp": "webp", "image/heic": "heic", "image/heif": "heif"}

func validObjectKey(event, key string) bool {
	return event != "" && strings.HasPrefix(key, event+"/") && !strings.Contains(key, "/../")
}

func validPhotoObjectKey(event, photo, key string) bool {
	prefix := event + "/" + photo + "/"
	return photo != "" && event != "" && !strings.ContainsAny(event+photo, "/\\") &&
		event != ".." && photo != ".." && strings.HasPrefix(key, prefix) && len(key) > len(prefix) &&
		!strings.Contains(key, "\\") && key == path.Clean(key)
}

func isMissingObject(err error) bool {
	var api smithy.APIError
	return errors.As(err, &api) && (api.ErrorCode() == "NotFound" || api.ErrorCode() == "NoSuchKey")
}

func (a *App) getURL(ctx context.Context, event, key, name string) (string, error) {
	lifetime, expiry, err := albumGrantLifetime(ctx, a.DB, event, time.Hour)
	if err != nil {
		return "", err
	}
	in := &s3.GetObjectInput{Bucket: &a.Bucket, Key: &key}
	if name != "" {
		in.ResponseContentDisposition = aws.String(mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	request, err := a.Browser.PresignGetObject(ctx, in, s3.WithPresignExpires(lifetime))
	if err != nil {
		return "", err
	}
	deadline, err := signedURLDeadline(request.URL, lifetime)
	if err != nil {
		return "", err
	}
	if err := checkAlbumGrantDeadline(expiry, deadline); err != nil {
		return "", err
	}
	return request.URL, nil
}

func (a *App) putURL(ctx context.Context, key, contentType string, size int64, lifetime time.Duration, singleUse bool) (string, time.Time, error) {
	input := &s3.PutObjectInput{Bucket: &a.Bucket, Key: &key, ContentType: &contentType, ContentLength: &size}
	if singleUse {
		input.IfNoneMatch = aws.String("*")
	}
	request, err := a.Browser.PresignPutObject(ctx, input, s3.WithPresignExpires(lifetime))
	if err != nil {
		return "", time.Time{}, err
	}
	deadline, err := signedURLDeadline(request.URL, lifetime)
	if err != nil {
		return "", time.Time{}, err
	}
	return request.URL, deadline, nil
}

func signedURLDeadline(raw string, lifetime time.Duration) (time.Time, error) {
	link, err := url.Parse(raw)
	if err != nil {
		return time.Time{}, errors.New("invalid signed URL")
	}
	signedAt, err := time.Parse("20060102T150405Z", link.Query().Get("X-Amz-Date"))
	if err != nil {
		return time.Time{}, errors.New("invalid signed URL timestamp")
	}
	return signedAt.Add(lifetime), nil
}

func (a *App) objectSize(ctx context.Context, key string) (int64, error) {
	result, err := a.S3.HeadObject(ctx, &s3.HeadObjectInput{Bucket: &a.Bucket, Key: &key})
	if err != nil {
		if isMissingObject(err) {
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
	place       uploadPlace
}

func (f uploadFile) valid() bool {
	_, err := hex.DecodeString(f.Hash)
	return imageTypes[f.ContentType] != "" && f.Name != "" && textLength(f.Name) <= 255 && len(f.Ext) > 0 && len(f.Ext) <= 10 &&
		f.Size > 0 && f.Size <= maxPhotoBytes && len(f.Hash) == 64 && f.Hash == strings.ToLower(f.Hash) && err == nil
}

type uploadPhoto struct {
	ID, Original, Status, Hash string
	Staging                    *string
	Expected                   *int64
	Ready                      bool
}

const uploadPhotoFields = `id,"originalKey",status,native_upload_key,COALESCE("fileHash",''),native_expected_size,native_ready_at IS NOT NULL`

func scanUploadPhoto(row pgx.Row) (uploadPhoto, error) {
	var p uploadPhoto
	err := row.Scan(&p.ID, &p.Original, &p.Status, &p.Staging, &p.Hash, &p.Expected, &p.Ready)
	return p, err
}

type uploadProblem struct {
	status int
	msg    string
}

func (p uploadProblem) Error() string { return p.msg }

var (
	guestNameRequired = uploadProblem{400, "A guest name is required"}
	uploadMissing     = uploadProblem{404, "Photo not found"}
	uploadScope       = uploadProblem{409, "Original has invalid object scope"}
	uploadMetadata    = uploadProblem{409, "Existing upload has different metadata"}
	uploadSize        = uploadProblem{409, "Original was not uploaded with the expected size"}
	uploadUnsent      = uploadProblem{409, "Original was not uploaded"}
	uploadHash        = uploadProblem{409, "Original was not uploaded with the expected SHA-256"}
)

func uploadFailure(err error) *web.Response {
	switch {
	case errors.Is(err, errAlbumInactive):
		return jsonResponse(Object{"error": "Album is not active", "code": "ALBUM_INACTIVE"}).WithStatus(403)
	case errors.Is(err, errAlbumQuotaFull):
		return jsonResponse(Object{"error": "Album capacity is full", "code": "ALBUM_QUOTA_FULL"}).WithStatus(409)
	case errors.Is(err, errAlbumStagingFull):
		return jsonResponse(Object{"error": "Upload staging capacity is full", "code": "ALBUM_STAGING_FULL"}).WithStatus(409)
	case errors.Is(err, errReservationMismatch):
		return problem(409, "Upload reservation does not match")
	case errors.Is(err, errInventoryBlocked):
		return jsonResponse(Object{"error": "Album storage is being reconciled; please try again later", "code": "ALBUM_RECONCILING"}).WithStatus(503)
	case errors.Is(err, errPaymentHold):
		return jsonResponse(Object{"error": "Album uploads are on payment hold", "code": "ALBUM_PAYMENT_HOLD"}).WithStatus(403)
	}
	var rejection uploadProblem
	if errors.As(err, &rejection) {
		if rejection == guestNameRequired {
			return jsonResponse(Object{"error": rejection.msg, "code": "GUEST_NAME_REQUIRED"}).WithStatus(rejection.status)
		}
		return problem(rejection.status, rejection.msg)
	}
	return failure(err)
}

func originalKey(event, photo, ext string) string {
	return event + "/" + photo + "/original." + ext
}

func stagingKey(event, photo, ext, guest string) string {
	name := "incoming"
	if guest != "" {
		name += "-" + guest
	}
	return event + "/" + photo + "/" + name + "." + ext
}

func guestUploadBinding(r *web.Request) string {
	a := From(r)
	cookie := r.CookieValue(a.CookiePrefix + "gallery_" + r.PathValue("slug"))
	// Store a one-way, domain-separated binding to the authorized gallery session.
	signature, _ := base64.StdEncoding.DecodeString(a.mac("pixshar-upload:"+cookie, base64.StdEncoding))
	return hex.EncodeToString(signature)
}

// A guest can unlock again for a fresh session, so the album has a ceiling of its own.
// The guest's limit comes first: a refused guest must not spend what the others share.
func (a *App) takeUploadStart(actor, event, guest string) (wait time.Duration) {
	budget := ownerUploadStarts
	if actor == "GUEST" {
		if wait = a.take("upload:"+actor+":"+event+":"+guest, guestUploadStarts, time.Minute, false); wait > 0 {
			return wait
		}
		budget = albumUploadStarts
	}
	return a.take("upload:"+actor+":"+event, budget, time.Minute, false)
}

func InitUpload(actor string) func(*web.Request, string) *web.Response {
	return func(r *web.Request, id string) *web.Response {
		var input struct {
			Files        []uploadFile `json:"files"`
			Photographer string       `json:"photographerName"`
			Upload       string       `json:"uploadId"`
		}
		if r.JSONInto(&input) != nil || len(input.Files) < 1 || len(input.Files) > 200 || textLength(input.Photographer) > 100 ||
			(input.Upload != "" && !uploadIDPattern.MatchString(input.Upload)) {
			return problem(400, "Invalid upload metadata")
		}
		order := make([]int, len(input.Files))
		for i, file := range input.Files {
			if !file.valid() {
				return problem(400, "Invalid upload metadata")
			}
			order[i] = i
		}
		// Concurrent batches take the deduplication locks in the same order.
		sort.SliceStable(order, func(i, j int) bool { return input.Files[order[i]].Hash < input.Files[order[j]].Hash })
		a := From(r)
		guest := ""
		if actor == "GUEST" {
			guest = guestUploadBinding(r)
		}
		if wait := a.takeUploadStart(actor, id, guest); wait > 0 {
			return problem(429, "Too many uploads. Please try again later.").
				WithHeader("Retry-After", retryAfter(wait))
		}
		photos := make([]Object, len(input.Files))
		err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
			albumBudget, err := lockAlbumUpload(r, tx, id)
			if errors.Is(err, pgx.ErrNoRows) {
				return uploadMissing
			}
			if err != nil {
				return err
			}
			if actor == "GUEST" && albumBudget.guestNameRequired && strings.TrimSpace(input.Photographer) == "" {
				return guestNameRequired
			}
			if err := placeUpload(r, tx, id, input.Upload, input.Files); err != nil {
				return err
			}
			for _, i := range order {
				result, err := a.initUpload(r, tx, id, actor, guest, strings.TrimSpace(input.Photographer), input.Files[i], albumBudget)
				if err != nil {
					return err
				}
				photos[i] = result
			}
			return nil
		})
		if err != nil {
			return uploadFailure(err)
		}
		return jsonResponse(Object{"photos": photos})
	}
}

func (a *App) initUpload(ctx context.Context, tx pgx.Tx, event, actor, guest, photographer string, file uploadFile, budget albumUploadBudget) (Object, error) {
	paidAlbum := budget.required
	photoID, ext := ID(), imageTypes[file.ContentType]
	canonical := stagingKey(event, photoID, ext, "")
	_, err := tx.Exec(ctx, `INSERT INTO photo(id,"eventId","photographerName","originalKey","displayKey","thumbKey",
		"uploadedBy","fileHash",native_expected_size,native_upload_key,native_probe_at,"createdAt","updatedAt",
		native_upload_id,native_upload_position,native_file_name)
		VALUES ($1,$2,NULLIF($3,''),$4,'','',$5,$6,$7,$8,now()+interval '30 seconds',COALESCE($9,now()),now(),
			NULLIF($10,''),$11,NULLIF($12,''))
		ON CONFLICT ("eventId","fileHash") DO NOTHING`,
		photoID, event, photographer, originalKey(event, photoID, ext), actor, file.Hash, file.Size, canonical,
		file.place.started, file.place.upload, file.place.position, file.place.name)
	if err != nil {
		return nil, err
	}
	p, err := scanUploadPhoto(tx.QueryRow(ctx, `SELECT `+uploadPhotoFields+` FROM photo
		WHERE "eventId"=$1 AND "fileHash"=$2 FOR UPDATE`, event, file.Hash))
	if err != nil {
		return nil, err
	}
	if !validPhotoObjectKey(event, p.ID, p.Original) || filepath.Ext(p.Original) != "."+ext ||
		(p.Expected != nil && *p.Expected != file.Size) {
		return nil, uploadMetadata
	}
	if paidAlbum {
		if err := reserveOriginalWithinBudget(ctx, tx, event, p.ID, file.Size, budget.limit); err != nil {
			return nil, err
		}
	}
	if p.Status == "PROCESSED" || p.Status == "PROCESSING" || (p.Status == "PENDING" && p.Ready) {
		return Object{"fileHash": file.Hash, "duplicate": true, "status": "DUPLICATE", "id": nil}, nil
	}
	canonical = stagingKey(event, p.ID, ext, "")
	if p.Original != originalKey(event, p.ID, ext) ||
		(p.Staging != nil && !validStagingKey(event, p.ID, ext, *p.Staging)) ||
		(p.Status != "FAILED" && (p.Staging == nil || p.Expected == nil)) {
		return nil, uploadMetadata
	}
	key := canonical
	attempt := ""
	if guest != "" || paidAlbum {
		digest := sha256.Sum256([]byte(ID()))
		attempt = hex.EncodeToString(digest[:])
		binding := attempt
		if guest != "" {
			binding = guest + "-" + attempt
		}
		key = stagingKey(event, p.ID, ext, binding)
	}
	staging := canonical
	if guest == "" {
		staging = key
	}
	// A compatible failed legacy row is adopted only after all stored metadata agrees.
	_, err = tx.Exec(ctx, `UPDATE photo SET native_expected_size=$2,native_upload_key=$3,
		native_probe_at=now()+interval '30 seconds',"updatedAt"=now(),
		attempts=CASE WHEN status='FAILED' THEN 0 ELSE attempts END,
		"lastError"=CASE WHEN status='FAILED' THEN NULL ELSE "lastError" END,
		native_received_at=CASE WHEN status='FAILED' THEN NULL ELSE native_received_at END,
		native_ready_at=NULL,native_claim=NULL,native_lease_until=NULL,status='PENDING'
		WHERE id=$1`, p.ID, file.Size, staging)
	if err != nil {
		return nil, err
	}
	lifetime, expiry, err := albumGrantLifetime(ctx, tx, event, putLifetime)
	if err != nil {
		return nil, err
	}
	if paidAlbum {
		if err := enqueueCleanup(ctx, tx, key, false, 16*time.Minute); err != nil {
			return nil, err
		}
		if err := reserveStagingWithinBudget(ctx, tx, event, p.ID, key, file.Size, time.Now().Add(lifetime+time.Minute), budget.limit); err != nil {
			return nil, err
		}
	}
	link, signedExpiry, err := a.putURL(ctx, key, file.ContentType, file.Size, lifetime, paidAlbum)
	if err != nil {
		return nil, err
	}
	if err := checkAlbumGrantDeadline(expiry, signedExpiry); err != nil {
		return nil, err
	}
	if paidAlbum {
		if _, err := tx.Exec(ctx, `UPDATE pixshar_staging_reservation SET grant_until=greatest(grant_until,$2) WHERE object_key=$1`, key, signedExpiry.Add(time.Minute)); err != nil {
			return nil, err
		}
	}
	if guest != "" {
		if _, err := tx.Exec(ctx, `INSERT INTO pixshar_guest_upload(photo_id,guest,object_key,photographer_name,attempt,probe_at,expires_at,put_expires_at)
			VALUES ($1,$2,$3,$5,$6,statement_timestamp()+interval '30 seconds',statement_timestamp()+interval '15 minutes',
				GREATEST(statement_timestamp()+interval '15 minutes',$4::timestamptz))
			ON CONFLICT (photo_id,guest,attempt) DO UPDATE SET object_key=excluded.object_key,
				photographer_name=excluded.photographer_name,probe_at=excluded.probe_at,expires_at=excluded.expires_at,
				put_expires_at=GREATEST(excluded.put_expires_at,
					COALESCE(pixshar_guest_upload.put_expires_at,pixshar_guest_upload.expires_at+interval '30 seconds'))`,
			p.ID, guest, key, signedExpiry, photographer, attempt); err != nil {
			return nil, err
		}
		if err := enqueueCleanup(ctx, tx, key, false, 16*time.Minute); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.Exec(ctx, `UPDATE photo SET native_put_expires_at=GREATEST(native_put_expires_at,
			statement_timestamp()+interval '15 minutes',$2::timestamptz)
			WHERE id=$1`, p.ID, signedExpiry); err != nil {
			return nil, err
		}
	}
	return Object{"fileHash": file.Hash, "duplicate": false, "status": "PENDING", "id": p.ID, "uploadUrl": link, "contentType": file.ContentType, "uploadToken": attempt, "singleUse": paidAlbum}, nil
}

func validStagingKey(event, photo, ext, key string) bool {
	if key == stagingKey(event, photo, ext, "") {
		return true
	}
	const bindingLength = sha256.Size * 2
	binding, found := strings.CutPrefix(key, event+"/"+photo+"/incoming-")
	if !found || !strings.HasSuffix(binding, "."+ext) {
		return false
	}
	binding = strings.TrimSuffix(binding, "."+ext)
	parts := strings.Split(binding, "-")
	if len(parts) < 1 || len(parts) > 2 {
		return false
	}
	for _, part := range parts {
		if len(part) != bindingLength {
			return false
		}
		if _, err := hex.DecodeString(part); err != nil {
			return false
		}
	}
	return true
}

type photoSelection struct {
	IDs []string `json:"photoIds"`
}

type completionSelection struct {
	photoSelection
	UploadTokens map[string]string `json:"uploadTokens"`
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

func (s completionSelection) validToken(id string) bool {
	token := s.UploadTokens[id]
	if token == "" {
		return true
	}
	if len(token) != sha256.Size*2 {
		return false
	}
	_, err := hex.DecodeString(token)
	return err == nil
}

type uploadCompletion struct {
	uploadPhoto
	Key          string
	Photographer *string
}

func CompleteUpload(actor string) func(*web.Request, string) *web.Response {
	return func(r *web.Request, event string) *web.Response {
		var selection completionSelection
		if r.JSONInto(&selection) != nil || !selection.valid(200) {
			return problem(400, "Invalid photo IDs")
		}
		guest := ""
		if actor == "GUEST" {
			guest = guestUploadBinding(r)
		}
		a := From(r)
		slices.Sort(selection.IDs)
		ids := slices.Compact(selection.IDs)
		if guest != "" && len(ids) == 1 && !selection.validToken(ids[0]) {
			return problem(400, "Invalid upload token")
		}
		if len(ids) > 1 {
			if err := a.completeBatch(r, event, ids, guest); err != nil {
				return uploadFailure(err)
			}
			return jsonResponse(Object{"ok": true}).WithStatus(202)
		}
		items := make([]uploadCompletion, 0, len(ids))
		for _, id := range ids {
			p, err := a.completion(r, a.DB, event, id, guest, selection.UploadTokens[id], false)
			if err != nil {
				return uploadFailure(err)
			}
			selected := p.Staging != nil && p.Key == *p.Staging
			settled := p.Status == "PROCESSED" || p.Status == "PROCESSING" || p.Ready
			if (!settled || (guest != "" && !selected)) && p.Status != "FAILED" {
				if err := a.verifyUpload(r, p, guest != ""); err != nil {
					return uploadFailure(err)
				}
			} else if guest != "" && p.Status == "FAILED" {
				return uploadFailure(uploadMetadata)
			}
			items = append(items, p)
		}
		// Match Init's lock order when the same files are in concurrent batches.
		slices.SortFunc(items, func(left, right uploadCompletion) int {
			if order := strings.Compare(left.Hash, right.Hash); order != 0 {
				return order
			}
			return strings.Compare(left.ID, right.ID)
		})
		err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
			if err := lockAlbumForUpload(r, tx, event); err != nil {
				return err
			}
			for _, item := range items {
				current, err := a.completion(r, tx, event, item.ID, guest, selection.UploadTokens[item.ID], true)
				if err != nil {
					return err
				}
				if !current.sameMetadata(item) {
					return uploadMetadata
				}
				if current.Status != "PENDING" || current.Ready {
					continue
				}
				if !current.matches(item) || item.Status != "PENDING" || item.Ready {
					return uploadMetadata
				}
				if err := queueUpload(r, tx, current, guest != ""); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			return uploadFailure(err)
		}
		return jsonResponse(Object{"ok": true}).WithStatus(202)
	}
}

func (a *App) completeBatch(ctx context.Context, event string, ids []string, guest string) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForUpload(ctx, tx, event); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT p.id,p."originalKey",p.status,p.native_upload_key,
            COALESCE(p."fileHash",''),p.native_expected_size,p.native_ready_at IS NOT NULL,
            CASE WHEN $3::text='' THEN COALESCE(p.native_upload_key,p."originalKey") ELSE
                (SELECT g.object_key FROM pixshar_guest_upload g WHERE g.photo_id=p.id AND g.guest=$3
                    AND g.expires_at>clock_timestamp() ORDER BY CASE WHEN g.attempt='' THEN 0 ELSE 1 END,g.expires_at DESC LIMIT 1) END
            FROM photo p WHERE p."eventId"=$1 AND p.id=ANY($2)
            ORDER BY COALESCE(p."fileHash",''),p.id FOR UPDATE OF p`, event, ids, guest)
		if err != nil {
			return err
		}
		var items []uploadCompletion
		for rows.Next() {
			var photo uploadPhoto
			var key *string
			if err := rows.Scan(&photo.ID, &photo.Original, &photo.Status, &photo.Staging, &photo.Hash, &photo.Expected, &photo.Ready, &key); err != nil {
				rows.Close()
				return err
			}
			if key == nil {
				rows.Close()
				return uploadMissing
			}
			item, err := completionForKey(event, guest, photo, *key)
			if err != nil {
				rows.Close()
				return err
			}
			items = append(items, item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		if len(items) != len(ids) {
			return uploadMissing
		}
		var pendingIDs []string
		for _, item := range items {
			if guest != "" && item.Status == "FAILED" {
				return uploadMetadata
			}
			if item.Status != "PENDING" || item.Ready {
				continue
			}
			if item.Staging != nil && (item.Hash == "" || item.Expected == nil || *item.Expected <= 0) {
				return uploadMetadata
			}
			pendingIDs = append(pendingIDs, item.ID)
		}
		if len(pendingIDs) == 0 {
			return nil
		}
		if guest == "" {
			_, err := tx.Exec(ctx, `UPDATE photo SET native_probe_at=now(),native_received_at=now() WHERE id=ANY($1)`, pendingIDs)
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE photo SET native_received_at=now() WHERE id=ANY($1)`, pendingIDs); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE pixshar_guest_upload SET probe_at=now()
			WHERE photo_id=ANY($1) AND guest=$2`, pendingIDs, guest)
		return err
	})
}

type rowQueryer interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}

func readUploadPhoto(ctx context.Context, db rowQueryer, event, id string, lock bool) (uploadPhoto, error) {
	suffix := ""
	if lock {
		suffix = " FOR UPDATE"
	}
	p, err := scanUploadPhoto(db.QueryRow(ctx, `SELECT `+uploadPhotoFields+` FROM photo WHERE "eventId"=$1 AND id=$2`+suffix, event, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return p, uploadMissing
	}
	return p, err
}

func (a *App) completion(ctx context.Context, db rowQueryer, event, id, guest, attempt string, lock bool) (uploadCompletion, error) {
	p, err := readUploadPhoto(ctx, db, event, id, lock)
	if err != nil {
		return uploadCompletion{}, err
	}
	key := p.Original
	var photographer *string
	if p.Staging != nil {
		key = *p.Staging
	}
	if guest != "" {
		err := db.QueryRow(ctx, `SELECT object_key,photographer_name FROM pixshar_guest_upload
            WHERE photo_id=$1 AND guest=$2 AND expires_at>clock_timestamp()
            AND ($3::text='' OR attempt=$3) ORDER BY CASE WHEN attempt='' THEN 0 ELSE 1 END, expires_at DESC LIMIT 1`, id, guest, attempt).Scan(&key, &photographer)
		if errors.Is(err, pgx.ErrNoRows) {
			return uploadCompletion{}, uploadMissing
		}
		if err != nil {
			return uploadCompletion{}, err
		}
	}
	result, err := completionForKey(event, guest, p, key)
	result.Photographer = photographer
	return result, err
}

func completionForKey(event, guest string, p uploadPhoto, key string) (uploadCompletion, error) {
	ext := strings.TrimPrefix(filepath.Ext(p.Original), ".")
	if !validPhotoObjectKey(event, p.ID, p.Original) || !validPhotoObjectKey(event, p.ID, key) ||
		(guest != "" && (p.Staging == nil || !(key == stagingKey(event, p.ID, ext, guest) || strings.HasPrefix(key, event+"/"+p.ID+"/incoming-"+guest+"-")) ||
			!validStagingKey(event, p.ID, ext, key))) ||
		(p.Staging != nil && (p.Original != originalKey(event, p.ID, ext) || !validStagingKey(event, p.ID, ext, *p.Staging))) {
		return uploadCompletion{}, uploadScope
	}
	return uploadCompletion{uploadPhoto: p, Key: key}, nil
}

func (p uploadCompletion) sameMetadata(other uploadCompletion) bool {
	return p.Original == other.Original && p.Hash == other.Hash && equalNullable(p.Expected, other.Expected)
}

func (p uploadCompletion) matches(other uploadCompletion) bool {
	return p.Key == other.Key && p.sameMetadata(other) && equalNullable(p.Photographer, other.Photographer)
}

func equalNullable[T comparable](left, right *T) bool {
	if left == nil || right == nil {
		return left == right
	}
	return *left == *right
}

func queueUpload(ctx context.Context, tx pgx.Tx, p uploadCompletion, guest bool) error {
	if guest {
		if _, err := tx.Exec(ctx, `UPDATE photo SET native_upload_key=$2,native_ready_at=now(),
            "photographerName"=CASE WHEN $3::text IS NULL THEN "photographerName" ELSE NULLIF($3,'') END WHERE id=$1`, p.ID, p.Key, p.Photographer); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM pixshar_object_cleanup WHERE key=$1 AND NOT prefix`, p.Key)
		return err
	}
	_, err := tx.Exec(ctx, `UPDATE photo SET native_ready_at=now() WHERE id=$1`, p.ID)
	return err
}

func (a *App) verifyUpload(ctx context.Context, p uploadCompletion, guest bool) error {
	if p.Staging == nil && !guest {
		// Already-written originals from before native staging carry no reservation.
		size, err := a.objectSize(ctx, p.Key)
		if err != nil {
			return err
		}
		if size <= 0 || size > maxPhotoBytes || (p.Expected != nil && size != *p.Expected) {
			return uploadSize
		}
		return nil
	}
	if p.Hash == "" || p.Expected == nil {
		return uploadMetadata
	}
	obj, err := a.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &p.Key})
	if isMissingObject(err) {
		return uploadUnsent
	}
	if err != nil {
		return err
	}
	defer obj.Body.Close()
	size := aws.ToInt64(obj.ContentLength)
	if size <= 0 || size > maxPhotoBytes || size != *p.Expected {
		return uploadSize
	}

	kind := imageTypes[aws.ToString(obj.ContentType)]
	if kind == "" || kind != strings.TrimPrefix(filepath.Ext(p.Original), ".") {
		return uploadMetadata
	}
	digest := sha256.New()
	n, err := io.Copy(digest, io.LimitReader(obj.Body, size+1))
	if err != nil {
		return err
	}
	if n != *p.Expected {
		return uploadSize
	}
	if hex.EncodeToString(digest.Sum(nil)) != p.Hash {
		return uploadHash
	}
	return nil
}

// A reservation whose file never arrived is not a photo yet: nobody else is told about it.
// Rows without an upload key predate reservations and always have an original.
const receivedPhoto = `NOT (status='PENDING' AND native_upload_key IS NOT NULL
        AND native_ready_at IS NULL AND native_received_at IS NULL)`

const photoCountFields = `'total',count(*),
        'pending',count(*) FILTER(WHERE status IN ('PENDING','PROCESSING')),
        'processed',count(*) FILTER(WHERE status='PROCESSED'),'failed',count(*) FILTER(WHERE status='FAILED')`
const countedPhotos = ` FROM photo WHERE "eventId"=$1 AND ` + receivedPhoto
const photoCounts = `SELECT jsonb_build_object(` + photoCountFields + `)` + countedPhotos

func counts(r *web.Request, id string) (Object, error) {
	return object(r, photoCounts, id)
}

func GuestUploadPolicy(r *web.Request, id string) *web.Response {
	value, err := object(r, `SELECT jsonb_build_object('guestNameRequired',"guestNameRequired") FROM event WHERE id=$1`, id)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value).WithHeader("Cache-Control", "private, no-store")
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
	var key, credit, name, format string
	guest := r.PathValue("slug") != ""
	err := a.DB.QueryRow(r, `SELECT "originalKey",COALESCE(NULLIF("photographerName",''),'photo'),
        COALESCE(native_file_name,''),COALESCE(native_original_format,'')
        FROM photo WHERE "eventId"=$1 AND id=$2 AND (NOT $3 OR status='PROCESSED')`, id, photo, guest).Scan(&key, &credit, &name, &format)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Photo not found")
	}
	if err != nil {
		return failure(err)
	}
	if !validPhotoObjectKey(id, photo, key) {
		return problem(404, "Photo not found")
	}
	url, err := a.getURL(r, id, key, photoFile(name, format, safeFilename(credit)+"-"+safeFilename(photo), key))
	if err != nil {
		return uploadFailure(err)
	}
	if err := recordUsage(r, a.DB, "download_link", ID(), id, 1); err != nil {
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
	return a.deletePrefixExcept(ctx, key, nil)
}

func (a *App) deletePrefixExcept(ctx context.Context, key string, keep map[string]bool) error {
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
			if object.Key == nil || !strings.HasPrefix(*object.Key, key) {
				return errors.New("S3 returned an object outside the requested prefix")
			}
			if !keep[*object.Key] {
				ids = append(ids, types.ObjectIdentifier{Key: object.Key})
			}
		}
		if len(ids) == 0 {
			continue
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
