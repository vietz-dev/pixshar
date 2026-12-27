package pixshar

import (
	"errors"
	"log"
	"regexp"
	"time"
	"unicode/utf16"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

const eventJSON = `to_jsonb(event)-ARRAY['passwordHash','native_gallery_password_version']||jsonb_build_object(
    'createdAt',to_char("createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
    'updatedAt',to_char("updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`
const photoJSON = `to_jsonb(photo)-ARRAY['native_ready_at','native_claim','native_lease_until','native_expected_size','native_put_expires_at','native_upload_key','native_probe_at']||
    jsonb_build_object('createdAt',to_char("createdAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
    'updatedAt',to_char("updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))`

func Events(r *web.Request, _ adminSession) *web.Response {
	if response := throttle(r, "events-index", 60); response != nil {
		return response
	}
	values, err := objects(r, `SELECT `+eventJSON+`||jsonb_build_object('_count',jsonb_build_object('photos',
        (SELECT count(*) FROM photo WHERE "eventId"=event.id))) FROM event ORDER BY "createdAt" DESC`)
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
	name := fields.text("name", 1, 200, false)
	slug := fields.text("slug", 1, 100, false)
	if _, ok := fields.data["slug"].(string); ok && !slugPattern.MatchString(slug) {
		fields.issues = append(fields.issues, Object{"code": "invalid_string", "validation": "regex", "message": "Invalid", "path": []string{"slug"}})
	}
	description := fields.text("description", 0, 1000, true)
	password := fields.text("password", 1, 128, false)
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
	value, err := object(r, `INSERT INTO event (id,slug,name,description,"passwordHash",password,status,"createdById","createdAt","updatedAt")
        VALUES ($1,$2,$3,NULLIF($4,''),$5,$6,'READY',$7,now(),now()) ON CONFLICT (slug) DO NOTHING RETURNING `+eventJSON,
		"c"+ID()[:24], slug, name, description, hash, encrypted, admin.ID)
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
	photos, err := photosWithURLs(r, id, false)
	if err != nil {
		return failure(err)
	}
	value["photos"] = photos
	return jsonResponse(value)
}

func ChangeGalleryPassword(r *web.Request, id string) *web.Response {
	var input struct {
		Password string `json:"password"`
	}
	if r.JSONInto(&input) != nil || input.Password == "" || textLength(input.Password) > 128 {
		return problem(400, "Invalid password")
	}
	a := From(r)
	hash, err := a.hash(r, input.Password)
	if err != nil {
		return failure(err)
	}
	encrypted, err := a.encrypt(input.Password)
	if err != nil {
		return failure(err)
	}
	_, err = a.DB.Exec(r, `UPDATE event SET "passwordHash"=$2,password=$3,native_gallery_password_version=native_gallery_password_version+1,"updatedAt"=now() WHERE id=$1`, id, hash, encrypted)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(Object{"success": true})
}

func DeleteEvent(r *web.Request, id string) *web.Response {
	a := From(r)
	err := pgx.BeginFunc(r, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(r, "DELETE FROM event WHERE id=$1", id); err != nil {
			return err
		}
		return enqueueCleanup(r, tx, id+"/", true, 16*time.Minute)
	})
	if err != nil {
		return failure(err)
	}
	if err := a.deletePrefix(r, id+"/"); err != nil {
		log.Printf("Pixshar event cleanup scheduled for retry: %v", err)
	}
	return jsonResponse(Object{"success": true})
}

func GalleryInfo(r *web.Request) *web.Response {
	value, err := object(r, `SELECT jsonb_build_object('id',id,'name',name,'description',description) FROM event WHERE slug=$1`, r.PathValue("slug"))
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
	err := a.DB.QueryRow(r, `SELECT id,"passwordHash",native_gallery_password_version FROM event WHERE slug=$1`, slug).Scan(&id, &hash, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Gallery not found")
	}
	if err != nil {
		return failure(err)
	}
	if a.take("unlock:"+slug+":"+clientIP(r), 5, time.Minute, false) > 0 {
		return problem(429, "Too many attempts. Please try again later.")
	}
	if !a.verify(r, password, hash) {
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
	value, err := object(r, `SELECT jsonb_build_object('id',id,'slug',slug,'name',name,'description',description) FROM event WHERE id=$1`, id)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem(404, "Gallery not found")
	}
	if err != nil {
		return failure(err)
	}
	value["photos"], err = photosWithURLs(r, id, true)
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func photosWithURLs(r *web.Request, id string, guest bool) ([]Object, error) {
	query := `SELECT ` + photoJSON + ` FROM photo WHERE "eventId"=$1 ORDER BY "createdAt" DESC,id`
	if guest {
		query = `SELECT jsonb_build_object('id',id,'photographerName',"photographerName",'status',status,
        'placeholderDataUrl',"placeholderDataUrl",'thumbKey',"thumbKey",'displayKey',"displayKey")
        FROM photo WHERE "eventId"=$1 AND status='PROCESSED' ORDER BY "createdAt" DESC,id`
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
				url, err = a.getURL(r, key, "")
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
