package pixshar

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	qrcode "github.com/skip2/go-qrcode"
	"go.laravel.com/web"
)

const eventJSON = `to_jsonb(event)-ARRAY['passwordHash','native_gallery_password_version','native_entitlement_required']||jsonb_build_object(
    'createdAt',to_char("createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
    'updatedAt',to_char("updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`
const photoJSON = `jsonb_build_object('id',id,'eventId',"eventId",'photographerName',"photographerName",
    'originalKey',"originalKey",'displayKey',"displayKey",'thumbKey',"thumbKey",'status',status,'uploadedBy',"uploadedBy",
    'fileHash',"fileHash",'attempts',attempts,'lastError',"lastError",'sizeBytes',"sizeBytes",
    'placeholderDataUrl',"placeholderDataUrl",` + photoPlaceJSON + `,
    'updatedAt',to_char("updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`

// A page inserts photos that arrive on the live stream by these fields, in the order of albumPhotoOrder.
const photoPlaceJSON = `'createdAt',to_char("createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),'uploadPosition',native_upload_position`

func Events(r *web.Request, admin adminSession) *web.Response {
	if response := throttle(r, "events-index", 60); response != nil {
		return response
	}
	values, err := objects(r, `SELECT `+eventJSON+`||jsonb_build_object('_count',jsonb_build_object('photos',
        (SELECT count(*) FROM photo WHERE "eventId"=event.id AND `+receivedPhoto+`)), 'accessState', CASE
        WHEN NOT event.native_entitlement_required THEN NULL
        WHEN EXISTS (SELECT 1 FROM pixshar_album_purchase p WHERE p.event_id=event.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp()) THEN NULL
        WHEN EXISTS (SELECT 1 FROM pixshar_album_purchase p WHERE p.event_id=event.id AND p.paid_at IS NOT NULL) THEN 'expired'
        ELSE 'pending' END) FROM event WHERE "createdById"=$1 ORDER BY "createdAt" DESC`, admin.ID)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(values)
}

var slugPattern = regexp.MustCompile("^[a-z0-9-]{1,100}$")

func textLength(value string) int { return len(utf16.Encode([]rune(value))) }

func CreateEvent(r *web.Request, admin adminSession) *web.Response {
	fields, response := readJSONFields(r)
	if response != nil {
		return response
	}
	name := fields.trimmedText("name", 1, 200)
	slug := fields.text("slug", 1, 100, false)
	if _, ok := fields.data["slug"].(string); ok && !slugPattern.MatchString(slug) {
		fields.issues = append(fields.issues, Object{"code": "invalid_string", "validation": "regex", "message": "Invalid", "path": []string{"slug"}})
	}
	description := fields.text("description", 0, 1000, true)
	password := fields.text("password", 1, 128, false)
	status := "READY"
	if rawStatus, ok := fields.data["status"]; ok {
		s, isStr := rawStatus.(string)
		if !isStr || (s != "DRAFT" && s != "READY") {
			fields.issues = append(fields.issues, Object{"code": "invalid_enum_value", "message": "Status must be DRAFT or READY", "path": []string{"status"}})
		} else {
			status = s
		}
	}
	if response := fields.response(); response != nil {
		return response
	}
	if response := throttle(r, "events-store", 50); response != nil {
		return response
	}
	a := From(r)
	hash, err := a.hash(r, password)
	if err != nil {
		return failure(err)
	}
	encrypted, err := a.encrypt(password)
	if err != nil {
		return failure(err)
	}
	value, err := object(r, `INSERT INTO event (id,slug,name,description,"passwordHash",password,status,"createdById",native_entitlement_required,"createdAt","updatedAt")
        VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,$7,$8,$9,now(),now()) ON CONFLICT (slug) DO NOTHING RETURNING `+eventJSON,
		"c"+ID()[:24], slug, name, description, hash, encrypted, status, admin.ID, a.PaidAlbumsEnabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(409, "Slug already exists")
	}
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value).WithStatus(201)
}

func EventDetail(r *web.Request, id string) *web.Response {
	if response := throttle(r, "event-detail:"+id, 60); response != nil {
		return response
	}
	value, err := object(r, `SELECT `+eventJSON+` FROM event WHERE id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Event not found")
	}
	if err != nil {
		return failure(err)
	}
	if stored, ok := value["password"].(string); ok {
		value["password"], err = From(r).decrypt(stored)
		if err != nil {
			return failure(err)
		}
	}
	active, pending, err := albumAccess(r, From(r).DB, id)
	if err != nil {
		return failure(err)
	}
	if !active {
		value["photos"] = []Object{}
		if pending {
			value["accessState"] = "pending"
		} else {
			value["accessState"] = "expired"
			delete(value, "password")
		}
		return jsonResponse(value)
	}
	photos, err := photosWithURLs(r, id, false)
	if errors.Is(err, errAlbumInactive) {
		value["photos"] = []Object{}
		value["accessState"] = "expired"
		delete(value, "password")
		return jsonResponse(value)
	}
	if err != nil {
		return failure(err)
	}
	value["photos"] = photos
	return jsonResponse(value)
}

func (a *App) prepareGalleryPassword(ctx context.Context, password string) (string, string, error) {
	hash, err := a.hash(ctx, password)
	if err != nil {
		return "", "", err
	}
	encrypted, err := a.encrypt(password)
	if err != nil {
		return "", "", err
	}
	return hash, encrypted, nil
}

func (a *App) updateEventFields(ctx context.Context, id string, hasName bool, name string, hasSlug bool, slug string, hasDescription bool, description string, hasStatus bool, status string, hasPassword bool, password string, hasGuestNameRequired bool, guestNameRequired bool) (Object, error) {
	var hash, encrypted string
	if hasPassword {
		var err error
		hash, encrypted, err = a.prepareGalleryPassword(ctx, password)
		if err != nil {
			return nil, err
		}
	}
	var value Object
	err := a.DB.QueryRow(ctx, `UPDATE event SET
        name = CASE WHEN $2 THEN $3 ELSE name END,
        slug = CASE WHEN $4 THEN $5 ELSE slug END,
        description = CASE WHEN $6 THEN NULLIF($7,'') ELSE description END,
        status = CASE WHEN $8 THEN $9 ELSE status END,
        "passwordHash" = CASE WHEN $10 THEN $11 ELSE "passwordHash" END,
        password = CASE WHEN $10 THEN $12 ELSE password END,
        native_gallery_password_version = CASE WHEN $10 THEN native_gallery_password_version + 1 ELSE native_gallery_password_version END,
        "guestNameRequired" = CASE WHEN $13 THEN $14 ELSE "guestNameRequired" END,
        "updatedAt" = now()
        WHERE id=$1 AND (NOT native_entitlement_required OR NOT EXISTS
            (SELECT 1 FROM pixshar_album_purchase p WHERE p.event_id=event.id AND p.paid_at IS NOT NULL AND p.expires_at<=clock_timestamp()))
        RETURNING `+eventJSON,
		id, hasName, name, hasSlug, slug, hasDescription, description, hasStatus, status, hasPassword, hash, encrypted, hasGuestNameRequired, guestNameRequired).Scan(&value)
	return value, err
}

func UpdateEvent(r *web.Request, id string) *web.Response {
	fields, response := readJSONFields(r)
	if response != nil {
		return response
	}
	var (
		hasName, hasSlug, hasDescription, hasStatus, hasPassword, hasGuestNameRequired bool
		name, slug, description, status, password                                      string
		guestNameRequired                                                              bool
	)
	if _, ok := fields.data["name"]; ok {
		hasName = true
		name = fields.trimmedText("name", 1, 200)
	}
	if _, ok := fields.data["slug"]; ok {
		hasSlug = true
		slug = fields.text("slug", 1, 100, false)
		if _, isStr := fields.data["slug"].(string); isStr && !slugPattern.MatchString(slug) {
			fields.issues = append(fields.issues, Object{"code": "invalid_string", "validation": "regex", "message": "Invalid", "path": []string{"slug"}})
		}
	}
	if rawDesc, ok := fields.data["description"]; ok {
		hasDescription = true
		if rawDesc != nil {
			description = fields.text("description", 0, 1000, true)
		}
	}
	if rawStatus, ok := fields.data["status"]; ok {
		hasStatus = true
		s, isStr := rawStatus.(string)
		if !isStr || (s != "DRAFT" && s != "READY") {
			fields.issues = append(fields.issues, Object{"code": "invalid_enum_value", "message": "Status must be DRAFT or READY", "path": []string{"status"}})
		} else {
			status = s
		}
	}
	if _, ok := fields.data["password"]; ok {
		hasPassword = true
		password = fields.text("password", 1, 128, false)
	}
	if raw, ok := fields.data["guestNameRequired"]; ok {
		hasGuestNameRequired = true
		var valid bool
		guestNameRequired, valid = raw.(bool)
		if !valid {
			return problem(400, "Invalid guest name requirement")
		}
	}
	if !hasName && !hasSlug && !hasDescription && !hasStatus && !hasPassword && !hasGuestNameRequired {
		return problem(400, "No fields to update")
	}
	if response := fields.response(); response != nil {
		return response
	}
	a := From(r)
	value, err := a.updateEventFields(r, id, hasName, name, hasSlug, slug, hasDescription, description, hasStatus, status, hasPassword, password, hasGuestNameRequired, guestNameRequired)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(403, "Album has expired")
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return problem(409, "Slug already exists")
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Event not found")
	}
	if err != nil {
		return failure(err)
	}
	if stored, ok := value["password"].(string); ok {
		value["password"], err = a.decrypt(stored)
		if err != nil {
			return failure(err)
		}
	}
	return jsonResponse(value)
}

func eventQRContent(origin, slug string) string {
	// QR codes intentionally encode only the gallery link and never the gallery password.
	return strings.TrimRight(origin, "/") + "/gallery/" + slug
}

func EventQR(r *web.Request, id string) *web.Response {
	a := From(r)
	var slug string
	err := a.DB.QueryRow(r, `SELECT slug FROM event WHERE id=$1`, id).Scan(&slug)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Event not found")
	}
	if err != nil {
		return failure(err)
	}
	galleryURL := eventQRContent(a.Origin, slug)
	png, err := qrcode.Encode(galleryURL, qrcode.Medium, 512)
	if err != nil {
		return failure(err)
	}
	header := http.Header{}
	header.Set("Content-Type", "image/png")
	header.Set("Cache-Control", "private, no-store")
	return &web.Response{Status: http.StatusOK, Header: header, Body: png}
}

func ChangeGalleryPassword(r *web.Request, id string) *web.Response {
	var input struct {
		Password string `json:"password"`
	}
	if r.JSONInto(&input) != nil || input.Password == "" || textLength(input.Password) > 128 {
		return problem(400, "Invalid password")
	}
	if _, err := From(r).updateEventFields(r, id, false, "", false, "", false, "", false, "", true, input.Password, false, false); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return problem(403, "Album has expired")
		}
		return failure(err)
	}
	return jsonResponse(Object{"success": true})
}

func DeleteEvent(r *web.Request, id string) *web.Response {
	if err := From(r).deleteAlbum(r, id); err != nil {
		return failure(err)
	}
	return jsonResponse(Object{"success": true})
}

func (a *App) deleteAlbum(ctx context.Context, id string) error {
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var locked string
		if err := tx.QueryRow(ctx, `SELECT id FROM event WHERE id=$1 FOR UPDATE`, id).Scan(&locked); err != nil {
			return err
		}
		var purchased bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pixshar_album_purchase WHERE event_id=$1)`, id).Scan(&purchased); err != nil {
			return err
		}
		if purchased {
			if !validPhotoObjectKey(id, "scope", id+"/scope/check") {
				return errors.New("invalid deleted album object scope")
			}
			if _, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET deleted_album_prefix=$2,
				purge_started_at=COALESCE(purge_started_at,clock_timestamp()),purge_completed_at=NULL,
				purge_next_at=greatest(COALESCE(purge_next_at,clock_timestamp()),clock_timestamp()+interval '16 minutes')
				WHERE event_id=$1`, id, id+"/"); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, "DELETE FROM event WHERE id=$1", id); err != nil {
			return err
		}
		return enqueueCleanup(ctx, tx, id+"/", true, 16*time.Minute)
	})
	if err != nil {
		return err
	}
	if err := a.deletePrefix(ctx, id+"/"); err != nil {
		log.Printf("Pixshar event cleanup scheduled for retry: %v", err)
	}
	return nil
}

func GalleryInfo(r *web.Request) *web.Response {
	value, err := object(r, `SELECT jsonb_build_object('id',id,'name',name,'description',description) FROM event WHERE slug=$1 AND status<>'DRAFT'
		AND (NOT native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
			WHERE p.event_id=event.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp()))`, r.PathValue("slug"))
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Gallery not found")
	}
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func Unlock(r *web.Request) *web.Response {
	if !validOrigin(r) {
		return problem(403, "Invalid origin")
	}
	fields, response := readJSONFields(r)
	if response != nil {
		return response
	}
	password := fields.text("password", 1, 128, false)
	if response := fields.response(); response != nil {
		return response
	}
	a := From(r)
	if err := a.Check(); err != nil {
		return failure(err)
	}
	slug := r.PathValue("slug")
	var id, hash string
	var version int64
	err := a.DB.QueryRow(r, `SELECT id,"passwordHash",native_gallery_password_version FROM event WHERE slug=$1 AND status<>'DRAFT'
		AND (NOT native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
			WHERE p.event_id=event.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp()))`, slug).Scan(&id, &hash, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Gallery not found")
	}
	if err != nil {
		return failure(err)
	}
	finish, wait := a.reserveGalleryGuess(r, slug, clientIP(r))
	if finish == nil {
		return problem(429, "Too many attempts. Please try again later.").WithHeader("Retry-After", retryAfter(wait))
	}
	correct := a.verify(r, password, hash)
	finish(correct)
	if !correct {
		a.count(`pixshar_gallery_unlocks_total{result="failure"}`)
		return problem(401, "Invalid password")
	}
	a.count(`pixshar_gallery_unlocks_total{result="success"}`)
	return jsonResponse(Object{"success": true}).WithCookie(a.cookie(a.CookiePrefix+"gallery_"+slug, a.galleryToken(id, version), week))
}

func Gallery(r *web.Request, id string) *web.Response {
	if response := throttle(r, "gallery-fetch:"+id, 120); response != nil {
		return response
	}
	value, err := object(r, `SELECT jsonb_build_object('id',id,'slug',slug,'name',name,'description',description,'guestNameRequired',"guestNameRequired") FROM event WHERE id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Gallery not found")
	}
	if err != nil {
		return failure(err)
	}
	value["photos"], err = photosWithURLs(r, id, true)
	if err != nil {
		return uploadFailure(err)
	}
	value["photoCounts"], err = counts(r, id)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func photosWithURLs(r *web.Request, id string, guest bool) ([]Object, error) {
	query := `SELECT ` + photoJSON + ` FROM photo WHERE "eventId"=$1 AND ` + receivedPhoto + ` ORDER BY ` + albumPhotoOrder
	if guest {
		query = `SELECT jsonb_build_object('id',id,'photographerName',"photographerName",'status',status,
        'placeholderDataUrl',"placeholderDataUrl",'thumbKey',"thumbKey",'displayKey',"displayKey",` + photoPlaceJSON + `)
        FROM photo WHERE "eventId"=$1 AND status='PROCESSED' ORDER BY ` + albumPhotoOrder
	}
	photos, err := objects(r, query, id)
	if err != nil {
		return nil, err
	}
	a := From(r)
	for _, photo := range photos {
		for _, variant := range []string{"thumb", "display"} {
			key, _ := photo[variant+"Key"].(string)
			url := ""
			if key != "" {
				if !validPhotoObjectKey(id, photo["id"].(string), key) {
					return nil, errors.New("photo variant outside event scope")
				}
				url, err = a.getURL(r, id, key, "")
				if err != nil {
					return nil, err
				}
			}
			photo[variant+"Url"] = url
			if guest {
				delete(photo, variant+"Key")
			}
		}
	}
	return photos, nil
}
