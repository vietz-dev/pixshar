package pixshar

import (
	"context"
	"crypto/sha256"
	"errors"
	"maps"
	"reflect"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

type photoSnapshot struct {
	mu       sync.Mutex
	refs     int
	photos   []Object
	status   Object
	access   string
	ready    bool
	started  uint64
	finished uint64
	err      error
	change   chan struct{}
	refresh  chan struct{}
	cancel   context.CancelFunc
}

func (a *App) acquirePhotoSnapshot(id string) *photoSnapshot {
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	if a.livePhotos == nil {
		a.livePhotos = make(map[string]*photoSnapshot)
	}
	snapshot := a.livePhotos[id]
	if snapshot == nil {
		ctx, cancel := context.WithCancel(context.Background())
		snapshot = &photoSnapshot{change: make(chan struct{}), refresh: make(chan struct{}), cancel: cancel}
		a.livePhotos[id] = snapshot
		go a.watchPhotos(ctx, id, snapshot)
	}
	snapshot.refs++
	return snapshot
}

func (a *App) releasePhotoSnapshot(id string, snapshot *photoSnapshot) {
	a.liveMu.Lock()
	defer a.liveMu.Unlock()
	snapshot.refs--
	if snapshot.refs == 0 {
		delete(a.livePhotos, id)
		snapshot.cancel()
	}
}

const livePhotoCounts = `SELECT jsonb_build_object(` + photoCountFields + `,
    'canRetryFailed',COALESCE(bool_or(` + retryableFailedPhoto + `),false))` + countedPhotos

func (a *App) watchPhotos(ctx context.Context, id string, snapshot *photoSnapshot) {
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		snapshot.mu.Lock()
		snapshot.started++
		generation := snapshot.started
		snapshot.mu.Unlock()
		rows, err := a.DB.Query(ctx, `SELECT jsonb_build_object('id',id,'photographerName',"photographerName",
            'placeholderDataUrl',"placeholderDataUrl",'thumbKey',"thumbKey",'displayKey',"displayKey",`+photoPlaceJSON+`) FROM photo
            WHERE "eventId"=$1 AND status='PROCESSED' ORDER BY "createdAt",id`, id)
		var photos []Object
		if err == nil {
			photos, err = pgx.CollectRows(rows, pgx.RowTo[Object])
		}
		var status Object
		// A guest's access depends on this, so a change has to wake the streams, which then recheck it.
		var access string
		if err == nil {
			err = a.DB.QueryRow(ctx, `SELECT (`+livePhotoCounts+`),
                COALESCE((SELECT slug||' '||status||' '||native_gallery_password_version FROM event WHERE id=$1),'')`, id).Scan(&status, &access)
		}
		if ctx.Err() != nil {
			return
		}
		snapshot.mu.Lock()
		if err != nil || !snapshot.ready || !reflect.DeepEqual(snapshot.photos, photos) || !reflect.DeepEqual(snapshot.status, status) || snapshot.access != access {
			snapshot.photos, snapshot.status, snapshot.access, snapshot.ready, snapshot.err = photos, status, access, true, err
			close(snapshot.change)
			snapshot.change = make(chan struct{})
		}
		snapshot.finished = generation
		close(snapshot.refresh)
		snapshot.refresh = make(chan struct{})
		snapshot.mu.Unlock()
		if err != nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (s *photoSnapshot) nextGeneration() uint64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started + 1
}

func (s *photoSnapshot) get() ([]Object, Object, <-chan struct{}, <-chan struct{}, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.photos, s.status, s.change, s.refresh, s.finished, s.err
}

func live(r *web.Request, id string, release func(), poll bool, step streamStep) *web.Response {
	a := From(r)
	var guest [32]byte
	isGuest := r.PathValue("slug") != ""
	if isGuest {
		guest = sha256.Sum256([]byte(r.CookieValue(a.CookiePrefix + "gallery_" + r.PathValue("slug"))))
		a.liveMu.Lock()
		if a.guestStreams == nil {
			a.guestStreams = make(map[[32]byte]int)
		}
		if a.guestStreams[guest] >= 4 {
			a.liveMu.Unlock()
			if release != nil {
				release()
			}
			return problem(429, "Too many active streams for this guest")
		}
		a.guestStreams[guest]++
		a.liveMu.Unlock()
	}
	cleanup := func() {
		if isGuest {
			a.liveMu.Lock()
			a.guestStreams[guest]--
			if a.guestStreams[guest] == 0 {
				delete(a.guestStreams, guest)
			}
			a.liveMu.Unlock()
		}
		if release != nil {
			release()
		}
	}
	select {
	case a.StreamSlots <- struct{}{}:
	default:
		cleanup()
		return problem(503, "Too many active streams")
	}
	r.AfterResponse(func() {
		<-a.StreamSlots
		cleanup()
	})
	stream := web.EventStream{WithoutEndEvent: true, Stream: func(send func(web.Event) error) error {
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		deadline := time.NewTimer(5 * time.Minute)
		defer deadline.Stop()
		var ticks <-chan time.Time
		if poll {
			ticker := time.NewTicker(time.Second)
			defer ticker.Stop()
			ticks = ticker.C
		}
		if !liveAuthorized(r, id) {
			return nil
		}
		if err := send(web.Event{Name: "keep-alive", Data: "ping"}); err != nil {
			return err
		}
		for {
			if !liveAuthorized(r, id) {
				return nil
			}
			changed, err := step(send)
			if errors.Is(err, errAlbumInactive) {
				return nil
			}
			if err != nil {
				return err
			}
			select {
			case <-r.Done():
				return nil
			case <-deadline.C:
				return nil
			case <-heartbeat.C:
				if !liveAuthorized(r, id) {
					return nil
				}
				if err := send(web.Event{Name: "keep-alive", Data: "ping"}); err != nil {
					return err
				}
			case <-ticks:
			case <-changed:
			}
		}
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
	if err != nil || admin.ID != owner {
		return false
	}
	active, _, err := albumAccess(r, a.DB, id)
	return err == nil && active
}

type streamStep func(send func(web.Event) error) (<-chan struct{}, error)

func PhotoStream(r *web.Request, id string) *web.Response {
	release, photos, err := photoUpdates(r, id)
	if err != nil {
		return failure(err)
	}
	return live(r, id, release, false, photos)
}

// OwnerStream adds both ZIP states to the photo updates. One connection carries them all because a browser
// opens at most six to a site over plain HTTP, counted across every tab.
func OwnerStream(r *web.Request, id string) *web.Response {
	release, photos, err := photoUpdates(r, id)
	if err != nil {
		return failure(err)
	}
	archives := make(map[string]Object)
	return live(r, id, release, true, func(send func(web.Event) error) (<-chan struct{}, error) {
		changed, err := photos(send)
		if err != nil {
			return nil, err
		}
		for _, quality := range []string{"DISPLAY", "ORIGINAL"} {
			current, err := archiveStatus(r, id, quality)
			if err != nil {
				return nil, err
			}
			if reflect.DeepEqual(current, archives[quality]) {
				continue
			}
			if err := send(web.Event{Name: "download-status", Data: current}); err != nil {
				return nil, err
			}
			archives[quality] = current
		}
		return changed, nil
	})
}

func photoUpdates(r *web.Request, id string) (release func(), step streamStep, err error) {
	var previous Object
	guest := r.PathValue("slug") != ""
	seen := make(map[string]bool)
	ids, err := objects(r, `SELECT jsonb_build_object('id',id) FROM photo WHERE "eventId"=$1 AND status='PROCESSED'`, id)
	if err != nil {
		return nil, nil, err
	}
	for _, photo := range ids {
		seen[photo["id"].(string)] = true
	}
	snapshot := From(r).acquirePhotoSnapshot(id)
	// A query already in flight can contain photos deleted before this stream opened.
	initial := snapshot.nextGeneration()
	// Share per-album photo and count snapshots from watchPhotos instead of polling DB per connection.
	return func() { From(r).releasePhotoSnapshot(id, snapshot) }, func(send func(web.Event) error) (<-chan struct{}, error) {
		photos, current, changed, refresh, finished, err := snapshot.get()
		if err != nil {
			return nil, err
		}
		if finished < initial {
			return refresh, nil
		}
		if guest && current != nil {
			current = maps.Clone(current)
			delete(current, "canRetryFailed")
		}
		if current != nil && !reflect.DeepEqual(previous, current) {
			if err := send(web.Event{Name: "photo-status", Data: current}); err != nil {
				return nil, err
			}
			previous = maps.Clone(current)
		}
		present := make(map[string]bool, len(photos))
		for _, photo := range photos {
			present[photo["id"].(string)] = true
		}
		var removed []string
		for key := range seen {
			if !present[key] {
				removed = append(removed, key)
				delete(seen, key)
			}
		}
		if removed != nil {
			if err := send(web.Event{Name: "photo-removed", Data: Object{"ids": removed}}); err != nil {
				return nil, err
			}
		}
		for _, shared := range photos {
			photo := maps.Clone(shared)
			key := photo["id"].(string)
			if seen[key] {
				continue
			}
			for _, variant := range []string{"thumb", "display"} {
				key := photo[variant+"Key"].(string)
				if !validPhotoObjectKey(id, photo["id"].(string), key) {
					return nil, nil
				}
				url, err := From(r).getURL(r, id, key, "")
				if err != nil {
					return nil, err
				}
				delete(photo, variant+"Key")
				photo[variant+"Url"] = url
			}
			if err := send(web.Event{Name: "photo-new", Data: photo}); err != nil {
				return nil, err
			}
			seen[key] = true
		}
		return changed, nil
	}, nil
}

func ArchiveStream(r *web.Request, id string) *web.Response {
	return archiveStream(r, id, r.PathValue("slug"))
}

func OwnerArchivesStream(r *web.Request, id string) *web.Response {
	slug, err := archiveSlug(r, id)
	if err != nil {
		return failure(err)
	}
	return archiveStream(r, id, slug)
}

func archiveStream(r *web.Request, id, slug string) *web.Response {
	guest := r.PathValue("slug") != ""
	if guest {
		if err := ensureDisplay(r, id); err != nil {
			return failure(err)
		}
	}
	var previous Object
	return live(r, id, nil, true, func(send func(web.Event) error) (<-chan struct{}, error) {
		var current Object
		var err error
		if guest {
			if err := ensureDisplay(r, id); err != nil {
				return nil, err
			}
		}
		if slug != "" {
			current, err = guestArchiveState(r, id)
		} else {
			current, err = archiveStatus(r, id, quality(r))
		}
		if err != nil {
			return nil, err
		}
		if reflect.DeepEqual(current, previous) {
			return nil, nil
		}
		previous = current
		if slug != "" {
			current, err = signArchives(r, id, slug, current)
			if err != nil {
				return nil, err
			}
		}
		return nil, send(web.Event{Name: "download-status", Data: current})
	})
}
