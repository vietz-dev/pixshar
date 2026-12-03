package pixshar

import (
	"go.laravel.com/web"
	"reflect"
	"time"
)

func live(r *web.Request, id string, step func(func(web.Event) error) error) *web.Response {
	a := From(r)
	select {
	case a.StreamSlots <- struct{}{}:
	default:
		return problem(503, "Too many active streams")
	}
	stream := web.EventStream{WithoutEndEvent: true, Stream: func(send func(web.Event) error) error {
		defer func() { <-a.StreamSlots }()
		timer := time.NewTicker(time.Second)
		defer timer.Stop()
		for tick := 0; tick < 300; tick++ {
			if tick%15 == 0 {
				if !liveAuthorized(r, id) {
					return nil
				}
				if err := send(web.Event{Name: "keep-alive", Data: "ping"}); err != nil {
					return err
				}
			}
			if err := step(send); err != nil {
				return err
			}
			select {
			case <-r.Done():
				return nil
			case <-timer.C:
			}
		}
		return nil
	}}
	return stream.Response().WithHeader("Cache-Control", "private, no-store").WithHeader("X-Accel-Buffering", "no")
}

func liveAuthorized(r *web.Request, id string) bool {
	a := From(r)
	if slug := r.PathValue("slug"); slug != "" {
		current, err := a.guestID(r, slug)
		return err == nil && current == id
	}
	admin, err := a.loadAdmin(r, true)
	if err != nil {
		return false
	}
	var owner string
	err = a.DB.QueryRow(r, `SELECT "createdById" FROM event WHERE id=$1`, id).Scan(&owner)
	return err == nil && admin.ID == owner
}

func PhotoStream(r *web.Request, id string) *web.Response {
	var previous Object
	seen := make(map[string]bool)
	ids, err := objects(r, `SELECT jsonb_build_object('id',id) FROM photo WHERE "eventId"=$1 AND status='PROCESSED'`, id)
	if err != nil {
		return failure(err)
	}
	for _, p := range ids {
		seen[p["id"].(string)] = true
	}
	return live(r, id, func(send func(web.Event) error) error {
		if r.PathValue("slug") == "" {
			current, err := counts(r, id)
			if err != nil {
				return err
			}
			if !reflect.DeepEqual(previous, current) {
				if err := send(web.Event{Name: "photo-status", Data: current}); err != nil {
					return err
				}
				previous = current
			}
		}
		photos, err := objects(r, `SELECT jsonb_build_object('id',id,'photographerName',"photographerName",
            'placeholderDataUrl',"placeholderDataUrl",'thumbKey',"thumbKey",'displayKey',"displayKey") FROM photo
            WHERE "eventId"=$1 AND status='PROCESSED' ORDER BY "createdAt",id`, id)
		if err != nil {
			return err
		}
		for _, photo := range photos {
			key := photo["id"].(string)
			if seen[key] {
				continue
			}
			for _, variant := range []string{"thumb", "display"} {
				key := photo[variant+"Key"].(string)
				if !validPhotoObjectKey(id, photo["id"].(string), key) {
					return nil
				}
				url, err := From(r).getURL(r, key, "")
				if err != nil {
					return err
				}
				delete(photo, variant+"Key")
				photo[variant+"Url"] = url
			}
			if err := send(web.Event{Name: "photo-new", Data: photo}); err != nil {
				return err
			}
			seen[key] = true
		}
		return nil
	})
}

func ArchiveStream(r *web.Request, id string) *web.Response {
	guest := r.PathValue("slug") != ""
	if guest {
		if err := ensureDisplay(r, id); err != nil {
			return failure(err)
		}
	}
	var previous any
	return live(r, id, func(send func(web.Event) error) error {
		current, err := archiveStatus(r, id, quality(r))
		if err != nil {
			return err
		}
		var snapshot any = current
		if guest {
			display, err := archiveStatus(r, id, "DISPLAY")
			if err != nil {
				return err
			}
			snapshot = []Object{display, current}
		}
		if reflect.DeepEqual(snapshot, previous) {
			return nil
		}
		previous = snapshot
		if guest {
			current, err = guestArchives(r, id)
			if err != nil {
				return err
			}
		}
		return send(web.Event{Name: "download-status", Data: current})
	})
}
