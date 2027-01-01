package pixshar

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"golang.org/x/text/unicode/norm"
)

var photoExtensions = []string{"jpg", "jpeg", "png", "webp", "heic", "heif"}

// Albums show the newest upload first and the photos of one upload in the order they were picked.
const albumPhotoOrder = `"createdAt" DESC,native_upload_position,id`

// photoName turns a submitted file name into one path segment without an extension.
// A guest chooses this text and ZIP tools write it to the downloader's disk, so nothing in it may
// name another folder, and it must fit the 255-byte limit of common file systems.
func photoName(file string) string {
	if slices.Contains(photoExtensions, strings.ToLower(strings.TrimPrefix(path.Ext(file), "."))) {
		file = strings.TrimSuffix(file, path.Ext(file))
	}
	name := strings.Map(func(r rune) rune {
		if strings.ContainsRune(`<>:"/\|?*`, r) || !unicode.IsGraphic(r) {
			return '_'
		}
		return r
	}, norm.NFC.String(file))
	for len(name) > 180 {
		_, size := utf8.DecodeLastRuneInString(name)
		name = name[:len(name)-size]
	}
	if name = strings.Trim(name, " ."); name == "" {
		return "photo"
	}
	return name
}

// photoFile joins a photo's stored name and format. Rows from before these were stored have neither.
func photoFile(name, format, fallback, key string) string {
	if name == "" {
		name = fallback
	}
	if format == "" {
		format = strings.TrimPrefix(path.Ext(key), ".")
	}
	// Former versions put the extension the browser sent into the object key unchecked.
	if !slices.Contains(photoExtensions, format) {
		format = "jpg"
	}
	return name + "." + format
}

type uploadPlace struct {
	upload, name string
	// Nil starts a new upload.
	started  *time.Time
	position int
}

// placeUpload numbers new files in the order sent and names them. The caller holds the event lock.
//
// Names are unique in the album regardless of case, format and photographer, and never change:
// ZIP parts are built at different times, and unpacking them together must not overwrite a photo.
func placeUpload(ctx context.Context, tx pgx.Tx, event, upload string, files []uploadFile) error {
	var place uploadPlace
	place.upload = upload
	// A browser sends a large upload in several requests; later ones continue the first.
	if err := tx.QueryRow(ctx, `SELECT min("createdAt"),COALESCE(max(native_upload_position)+1,0) FROM photo
		WHERE "eventId"=$1 AND native_upload_id=$2`, event, upload).Scan(&place.started, &place.position); err != nil {
		return err
	}
	rows, err := tx.Query(ctx, `SELECT COALESCE("fileHash",''),COALESCE(native_file_name,id) FROM photo WHERE "eventId"=$1`, event)
	if err != nil {
		return err
	}
	known, taken := make(map[string]bool), make(map[string]bool)
	var hash, name string
	if _, err := pgx.ForEachRow(rows, []any{&hash, &name}, func() error {
		known[hash], taken[strings.ToLower(name)] = true, true
		return nil
	}); err != nil {
		return err
	}
	next := make(map[string]int)
	for i := range files {
		if known[files[i].Hash] {
			continue
		}
		known[files[i].Hash] = true
		base := photoName(files[i].Name)
		place.name = base
		key := strings.ToLower(base)
		for n := max(next[key], 2); taken[strings.ToLower(place.name)]; n++ {
			place.name = fmt.Sprintf("%s (%d)", base, n)
			next[key] = n + 1
		}
		taken[strings.ToLower(place.name)] = true
		files[i].place = place
		place.position++
	}
	return nil
}
