package pixshar

import (
	"errors"
	"fmt"
	"maps"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

var archiveMessages = map[string]string{
	"DEBOUNCING": "Waiting for uploads to settle.", "QUEUED": "Queued for building.", "BUILDING": "Building archive…",
	"READY": "Archive ready for download.", "FAILED": "Archive build failed.", "CANCELLED": "Archive build was cancelled.",
	"NONE": "No archive created yet.",
}

func quality(r *web.Request) string {
	if r.URL.Query().Get("quality") == "DISPLAY" {
		return "DISPLAY"
	}
	return "ORIGINAL"
}

func archiveStatusBase(r *web.Request, id, quality string) (Object, error) {
	if err := From(r).reconcileArchivePrivacy(r, id); err != nil {
		return nil, err
	}
	value, err := object(r, `SELECT jsonb_build_object('quality',quality,'status',status,'photoCount',"photoCount",
        'processedPhotos',"processedPhotos",'uploadProgress',"uploadProgress",'totalSizeBytes',"totalSizeBytes",
        'partCount',"partCount",'debounceUntil',to_char("debounceUntil",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'),
        'failureReason',"failureReason",'updatedAt',to_char("updatedAt",'YYYY-MM-DD"T"HH24:MI:SS.MS"Z"'))
        FROM download_job WHERE "eventId"=$1 AND quality=$2::text::"ArchiveQuality"`, id, quality)
	if errors.Is(err, pgx.ErrNoRows) {
		value = Object{"quality": quality, "status": "NONE", "photoCount": 0, "processedPhotos": 0, "uploadProgress": 0,
			"totalSizeBytes": nil, "partCount": 0, "debounceUntil": nil, "failureReason": nil, "updatedAt": nil}
	} else if err != nil {
		return nil, err
	}
	value["message"] = archiveMessages[value["status"].(string)]
	return value, nil
}

func archiveStatus(r *web.Request, id, quality string) (Object, error) {
	value, err := archiveStatusBase(r, id, quality)
	if err != nil {
		return nil, err
	}
	var total int
	err = From(r).DB.QueryRow(r, `SELECT count(*) FROM photo WHERE "eventId"=$1 AND status='PROCESSED'`, id).Scan(&total)
	value["totalPhotos"] = total
	return value, err
}

func ArchiveStatus(r *web.Request, id string) *web.Response {
	if response := throttle(r, "admin-download-status:"+id, 60); response != nil {
		return response
	}
	value, err := archiveStatus(r, id, quality(r))
	if err != nil {
		return failure(err)
	}
	return jsonResponse(value)
}

func ensureDisplay(r *web.Request, id string) error {
	a := From(r)
	_, err := a.DB.Exec(r, `INSERT INTO download_job(id,"eventId",quality,status,"debounceUntil","debounceStartedAt","createdAt","updatedAt")
        SELECT $1,$2,'DISPLAY','DEBOUNCING',now()+make_interval(secs=>$3),now(),now(),now()
        WHERE NOT EXISTS (SELECT 1 FROM download_job WHERE "eventId"=$2 AND quality='DISPLAY')
          AND EXISTS (SELECT 1 FROM event e WHERE e.id=$2 AND
              (NOT e.native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
                  WHERE p.event_id=e.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp())))
          AND pg_try_advisory_xact_lock(hashtextextended($2, 68423991))
        ON CONFLICT("eventId",quality) DO NOTHING`, ID(), id, a.Debounce.Seconds())
	return err
}

func guestArchiveState(r *web.Request, id string) (Object, error) {
	display, err := archiveVariant(r, id, "DISPLAY")
	if err != nil {
		return nil, err
	}
	original, err := archiveVariant(r, id, "ORIGINAL")
	if err != nil {
		return nil, err
	}
	value := Object{"defaultQuality": "DISPLAY", "variants": Object{"DISPLAY": display, "ORIGINAL": original}}
	for key, item := range display {
		value[key] = item
	}
	return value, nil
}

func signArchives(r *web.Request, event, slug string, state Object) (Object, error) {
	value := maps.Clone(state)
	variants := make(Object)
	var issued int64
	for quality, raw := range state["variants"].(Object) {
		variant := maps.Clone(raw.(Object))
		parts := variant["parts"].([]Object)
		signed := make([]Object, 0, len(parts))
		base := safeFilename(slug)
		if quality == "DISPLAY" {
			base += "-kompakt"
		}
		for _, part := range parts {
			copy := maps.Clone(part)
			name := base + ".zip"
			if len(parts) > 1 {
				name = fmt.Sprintf("%s-part-%d-of-%d.zip", base, part["index"].(int), len(parts))
			}
			url, err := From(r).getURL(r, event, part["url"].(string), name)
			if err != nil {
				return nil, err
			}
			copy["url"] = url
			signed = append(signed, copy)
			issued++
		}
		variant["parts"] = signed
		variants[quality] = variant
	}
	if issued > 0 {
		if err := recordUsage(r, From(r).DB, "download_link", ID(), event, issued); err != nil {
			return nil, err
		}
	}
	value["variants"] = variants
	for key, item := range variants["DISPLAY"].(Object) {
		value[key] = item
	}
	return value, nil
}

func archiveDownloadResponse(r *web.Request, id, slug string) *web.Response {
	state, err := guestArchiveState(r, id)
	if err != nil {
		return uploadFailure(err)
	}
	value, err := signArchives(r, id, slug, state)
	if err != nil {
		return uploadFailure(err)
	}
	return jsonResponse(value)
}

func archiveSlug(r *web.Request, id string) (string, error) {
	var slug string
	err := From(r).DB.QueryRow(r, `SELECT slug FROM event WHERE id=$1`, id).Scan(&slug)
	return slug, err
}

func OwnerArchives(r *web.Request, id string) *web.Response {
	if response := throttle(r, "owner-download:"+id, 30); response != nil {
		return response
	}
	slug, err := archiveSlug(r, id)
	if err != nil {
		return failure(err)
	}
	return archiveDownloadResponse(r, id, slug)
}

func archiveVariant(r *web.Request, id, quality string) (Object, error) {
	a := From(r)
	var job string
	err := a.DB.QueryRow(r, `SELECT id FROM download_job WHERE "eventId"=$1 AND quality=$2::text::"ArchiveQuality"`, id, quality).Scan(&job)
	if errors.Is(err, pgx.ErrNoRows) {
		return Object{"status": "NONE", "parts": []Object{}, "partCount": 0, "photoCount": 0, "totalSizeBytes": 0,
			"building": false, "message": archiveMessages["NONE"]}, nil
	}
	if err != nil {
		return nil, err
	}
	state, err := archiveStatusBase(r, id, quality)
	if err != nil {
		return nil, err
	}
	parts, err := a.archivePartsVisible(r, job, id)
	if err != nil {
		return nil, err
	}
	count := 0
	for _, part := range parts {
		if part.Key != "" {
			count++
		}
	}
	payload := make([]Object, 0, count)
	var size int64
	photoCount := 0
	jobStatus := state["status"].(string)
	building := jobStatus == "DEBOUNCING" || jobStatus == "QUEUED" || jobStatus == "BUILDING"
	for _, part := range parts {
		if part.Key == "" {
			continue
		}
		if !validObjectKey(id, part.Key) {
			return nil, errors.New("archive key outside event scope")
		}
		// A cancelled or failed job leaves its parts stale with nothing rebuilding them.
		stale := part.Status == "STALE" && building
		size += part.Size
		photoCount += part.PhotoCount
		payload = append(payload, Object{"index": part.Index, "url": part.Key, "sizeBytes": part.Size, "photoCount": part.PhotoCount,
			"membershipSig": part.Signature, "rebuilding": stale})
	}
	status := "NONE"
	switch jobStatus {
	case "FAILED", "CANCELLED":
		status = "FAILED"
	case "DEBOUNCING":
		status = "DEBOUNCING"
	case "BUILDING", "QUEUED":
		status = "BUILDING"
	}
	if count > 0 {
		status = "READY"
	}
	message := archiveMessages[status]
	if status == "READY" && building {
		message = "Some parts are still being prepared."
	}
	return Object{"status": status, "parts": payload, "partCount": count, "photoCount": photoCount, "totalSizeBytes": size,
		"building": building, "message": message, "debounceUntil": state["debounceUntil"], "processedPhotos": state["processedPhotos"],
		"uploadProgress": state["uploadProgress"]}, nil
}

func GuestArchives(r *web.Request, id string) *web.Response {
	if response := throttle(r, "guest-download:"+id, 30); response != nil {
		return response
	}
	if err := ensureDisplay(r, id); err != nil {
		return failure(err)
	}
	return archiveDownloadResponse(r, id, r.PathValue("slug"))
}

func QueueArchives(rebuild bool) func(*web.Request, string) *web.Response {
	return func(r *web.Request, id string) *web.Response {
		err := pgx.BeginFunc(r, From(r).DB, func(tx pgx.Tx) error {
			if err := lockAlbumForMedia(r, tx, id); err != nil {
				return err
			}
			var job string
			err := tx.QueryRow(r, `UPDATE download_job SET status='QUEUED',"queuedAt"=now(),native_claim=NULL,native_lease_until=NULL,
                native_revision=native_revision+1,"updatedAt"=now(),"failureReason"=NULL
                WHERE "eventId"=$1 AND quality=$2::text::"ArchiveQuality" AND ($3 OR status IN ('DEBOUNCING','QUEUED','FAILED','CANCELLED'))
                RETURNING id`, id, quality(r), rebuild).Scan(&job)
			if errors.Is(err, pgx.ErrNoRows) {
				return nil
			}
			if err != nil || !rebuild {
				return err
			}
			_, err = tx.Exec(r, `UPDATE download_archive_part SET status='STALE' WHERE "jobId"=$1`, job)
			return err
		})
		if err != nil {
			return uploadFailure(err)
		}
		return jsonResponse(Object{"success": true})
	}
}

func CancelArchives(r *web.Request, id string) *web.Response {
	err := pgx.BeginFunc(r, From(r).DB, func(tx pgx.Tx) error {
		if err := lockAlbumForMedia(r, tx, id); err != nil {
			return err
		}
		_, err := tx.Exec(r, `UPDATE download_job SET status='CANCELLED',native_revision=native_revision+1,
			native_claim=NULL,native_lease_until=NULL,"updatedAt"=now() WHERE "eventId"=$1 AND quality=$2::text::"ArchiveQuality"
			AND status IN ('DEBOUNCING','QUEUED','BUILDING')`, id, quality(r))
		return err
	})
	if err != nil {
		return uploadFailure(err)
	}
	return jsonResponse(Object{"success": true})
}
