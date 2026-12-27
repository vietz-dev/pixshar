package pixshar

import (
	"context"
	"crypto/sha256"
	"maps"
	"reflect"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"go.laravel.com/web"
)

type photoSnapshot struct {
	mu       sync.Mutex
	refs     int
	photos   []Object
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

func (a *App) watchPhotos(ctx context.Context, id string, snapshot *photoSnapshot) {
	timer := time.NewTicker(time.Second)
	defer timer.Stop()
	for {
		snapshot.mu.Lock()
		snapshot.started++
		generation := snapshot.started
		snapshot.mu.Unlock()
		rows, err := a.DB.Query(ctx, `SELECT jsonb_build_object('id',id,'photographerName',"photographerName",
            'placeholderDataUrl',"placeholderDataUrl",'thumbKey',"thumbKey",'displayKey',"displayKey") FROM photo
            WHERE "eventId"=$1 AND status='PROCESSED' ORDER BY "createdAt",id`, id)
		var photos []Object
		if err == nil {
			photos, err = pgx.CollectRows(rows, pgx.RowTo[Object])
		}
		if ctx.Err() != nil {
			return
		}
		snapshot.mu.Lock()
		if err != nil || !snapshot.ready || !reflect.DeepEqual(snapshot.photos, photos) {
			snapshot.photos, snapshot.ready, snapshot.err = photos, true, err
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

func (s *photoSnapshot) get() ([]Object, <-chan struct{}, <-chan struct{}, uint64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.photos, s.change, s.refresh, s.finished, s.err
}

func live(r *web.Request, id string, release func(), poll bool, step func(func(web.Event) error) (<-chan struct{}, error)) *web.Response {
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
	return err == nil && admin.ID == owner
}

func PhotoStream(r *web.Request, id string) *web.Response {
	var previous Object
	seen := make(map[string]bool)
	ids, err := objects(r, `SELECT jsonb_build_object('id',id) FROM photo WHERE "eventId"=$1 AND status='PROCESSED'`, id)
	if err != nil {
		return failure(err)
	}
	for _, photo := range ids {
		seen[photo["id"].(string)] = true
	}
	snapshot := From(r).acquirePhotoSnapshot(id)
	// A query already in flight can contain photos deleted before this stream opened.
	initial := snapshot.nextGeneration()
	return live(r, id, func() { From(r).releasePhotoSnapshot(id, snapshot) }, r.PathValue("slug") == "", func(send func(web.Event) error) (<-chan struct{}, error) {
		if r.PathValue("slug") == "" {
			current, err := counts(r, id)
			if err != nil {
				return nil, err
			}
			if !reflect.DeepEqual(previous, current) {
				if err := send(web.Event{Name: "photo-status", Data: current}); err != nil {
					return nil, err
				}
				previous = current
			}
		}
		photos, changed, refresh, finished, err := snapshot.get()
		if err != nil {
			return nil, err
		}
		if finished < initial {
			return refresh, nil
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
				url, err := From(r).getURL(r, key, "")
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
	})
}

func archiveStreamSnapshot(value Object) Object {
	variants := value["variants"].(Object)
	snapshot := make(Object, len(variants))
	for quality, raw := range variants {
		variant := maps.Clone(raw.(Object))
		parts := variant["parts"].([]Object)
		stable := make([]Object, 0, len(parts))
		for _, part := range parts {
			copy := maps.Clone(part)
			// Presigned query parameters change even when the archive does not.
			copy["url"], _, _ = strings.Cut(part["url"].(string), "?")
			stable = append(stable, copy)
		}
		variant["parts"] = stable
		snapshot[quality] = variant
	}
	return snapshot
}

func ArchiveStream(r *web.Request, id string) *web.Response {
	guest := r.PathValue("slug") != ""
	if guest {
		if err := ensureDisplay(r, id); err != nil {
			return failure(err)
		}
	}
	var previous any
	return live(r, id, nil, true, func(send func(web.Event) error) (<-chan struct{}, error) {
		var current Object
		var snapshot any
		var err error
		if guest {
			current, err = guestArchives(r, id)
			if err == nil {
				snapshot = archiveStreamSnapshot(current)
			}
		} else {
			current, err = archiveStatus(r, id, quality(r))
			snapshot = current
		}
		if err != nil {
			return nil, err
		}
		if reflect.DeepEqual(snapshot, previous) {
			return nil, nil
		}
		previous = snapshot
		return nil, send(web.Event{Name: "download-status", Data: current})
	})
}
