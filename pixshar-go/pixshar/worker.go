package pixshar

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/smithy-go"
	"github.com/jackc/pgx/v5"
)

var invalidImage = errors.New("invalid or oversized original")
var errPhotoSuperseded = errors.New("photo publication was superseded")

const incompleteUploadMessage = "Upload did not complete"

type photoClaim struct {
	ID, Event, Source, Original, Token, Hash string
	Staged                                   bool
	Expected                                 int64
}

func (a *App) Work(ctx context.Context) error {
	if err := a.DB.Ping(ctx); err != nil {
		return err
	}
	if _, err := exec.LookPath(a.Tool); err != nil {
		return fmt.Errorf("locate ImageMagick: %w", err)
	}
	var workers sync.WaitGroup
	run := func(timeout time.Duration, operation func(context.Context) error) {
		workers.Go(func() {
			for ctx.Err() == nil {
				var jobCtx context.Context
				var cancel context.CancelFunc
				if timeout > 0 {
					jobCtx, cancel = context.WithTimeout(context.WithoutCancel(ctx), timeout)
				} else {
					jobCtx, cancel = context.WithCancel(context.WithoutCancel(ctx))
				}
				err := operation(jobCtx)
				cancel()
				if err == nil {
					continue
				}
				if !errors.Is(err, pgx.ErrNoRows) {
					log.Printf("Pixshar worker: %v", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
		})
	}
	run(100*time.Second, a.workPhoto)
	run(100*time.Second, a.workPhoto)
	run(100*time.Second, a.probeUploads)
	run(100*time.Second, a.probeGuestUploads)
	run(100*time.Second, a.cleanObjects)
	run(100*time.Second, a.releaseAbandonedReservation)
	run(100*time.Second, a.purgeExpiredAlbum)
	run(100*time.Second, a.purgeDeletedAlbum)
	run(100*time.Second, a.sendAlbumReminder)
	run(100*time.Second, a.sendPaymentNotification)
	run(100*time.Second, a.reconcileStripePayment)
	run(100*time.Second, a.reconcileAlbumInventory)
	run(100*time.Second, a.reconcileDeletedAlbumInventory)
	run(0, a.workArchive)
	workers.Wait()
	return nil
}

func (a *App) claimPhoto(ctx context.Context) (photoClaim, error) {
	claim := photoClaim{Token: ID()}
	err := a.DB.QueryRow(ctx, `WITH next AS (
        SELECT id FROM photo
        WHERE native_ready_at<=now() AND (
            status='PENDING' OR (status='PROCESSING' AND native_lease_until<=now()))
        AND EXISTS (SELECT 1 FROM event e WHERE e.id=photo."eventId" AND
            (NOT e.native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
                WHERE p.event_id=e.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp() AND NOT p.inventory_blocked AND p.payment_hold_reason IS NULL)))
        ORDER BY native_ready_at,id FOR UPDATE SKIP LOCKED LIMIT 1
        )
        UPDATE photo p SET status='PROCESSING',native_claim=$1,native_lease_until=now()+interval '2 minutes',
            attempts=least(p.attempts+1,1000000),"updatedAt"=now()
        FROM next WHERE p.id=next.id
        RETURNING p.id,p."eventId",COALESCE(p.native_upload_key,p."originalKey"),p."originalKey",
            COALESCE(p."fileHash",''),p.native_upload_key IS NOT NULL,COALESCE(p.native_expected_size,0)`, claim.Token).
		Scan(&claim.ID, &claim.Event, &claim.Source, &claim.Original, &claim.Hash, &claim.Staged, &claim.Expected)
	return claim, err
}

func (a *App) workPhoto(ctx context.Context) error {
	claim, err := a.claimPhoto(ctx)
	if err != nil {
		return err
	}
	if err := a.processPhoto(ctx, claim); err != nil {
		if errors.Is(err, errPhotoSuperseded) {
			a.count(`pixshar_worker_jobs_total{job="photo",result="superseded"}`)
			return nil
		}
		failCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		a.count(`pixshar_worker_jobs_total{job="photo",result="failure"}`)
		terminal := errors.Is(err, invalidImage)
		updateErr := pgx.BeginFunc(failCtx, a.DB, func(tx pgx.Tx) error {
			tag, updateErr := tx.Exec(failCtx, `UPDATE photo SET status=CASE WHEN $4 THEN 'FAILED' ELSE 'PENDING' END,
            native_claim=NULL,native_lease_until=NULL,
            native_ready_at=CASE WHEN $4 THEN NULL ELSE now()+least(attempts,150)*interval '2 seconds' END,
            "lastError"=$3,"updatedAt"=now()
            WHERE id=$1 AND native_claim=$2 AND native_lease_until>now()`, claim.ID, claim.Token, err.Error(), terminal)
			if updateErr != nil || tag.RowsAffected() == 0 || !terminal || !claim.Staged {
				return updateErr
			}
			return enqueueCleanup(failCtx, tx, claim.Source, false, 16*time.Minute)
		})
		return errors.Join(err, updateErr)
	}
	a.count(`pixshar_worker_jobs_total{job="photo",result="success"}`)
	return nil
}

func (a *App) processPhoto(ctx context.Context, claim photoClaim) error {
	if !validPhotoObjectKey(claim.Event, claim.ID, claim.Source) || !validPhotoObjectKey(claim.Event, claim.ID, claim.Original) {
		return errors.New("invalid object scope")
	}
	extension := strings.TrimPrefix(filepath.Ext(claim.Original), ".")
	if claim.Staged && (claim.Original != originalKey(claim.Event, claim.ID, extension) ||
		!validStagingKey(claim.Event, claim.ID, extension, claim.Source) || claim.Expected <= 0) {
		return errors.New("invalid staging metadata")
	}
	dir, err := os.MkdirTemp("", "pixshar-photo-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	input := filepath.Join(dir, "input")
	original, err := a.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &claim.Source})
	if err != nil {
		return err
	}
	if claim.Staged && imageTypes[aws.ToString(original.ContentType)] != extension {
		original.Body.Close()
		return errors.New("original MIME type does not match")
	}
	file, err := os.Create(input)
	if err != nil {
		original.Body.Close()
		return err
	}
	digest := sha256.New()
	size, err := io.Copy(io.MultiWriter(file, digest), io.LimitReader(original.Body, maxPhotoBytes+1))
	err = errors.Join(err, original.Body.Close(), file.Close())
	if err != nil {
		return err
	}
	if original.ContentLength != nil && *original.ContentLength >= 0 && size != *original.ContentLength {
		return errors.New("storage returned an incomplete original")
	}
	if claim.Expected != 0 && size != claim.Expected {
		return errors.New("original size does not match")
	}
	if size <= 0 {
		return invalidImage
	}
	if size > maxPhotoBytes {
		return errors.New("original exceeds upload size limit")
	}
	originalBytes := size
	if claim.Staged && hex.EncodeToString(digest.Sum(nil)) != claim.Hash {
		return errors.New("original SHA-256 does not match")
	}
	kind, err := a.inspectPhoto(ctx, input)
	if err != nil {
		return err
	}
	output, err := a.renderVariants(ctx, kind+":"+input, dir)
	if err != nil {
		return err
	}
	prefix := claim.Event + "/" + claim.ID + "/go-" + claim.Token
	originalKey := claim.Original
	displayKey, thumbKey := prefix+"-display.jpg", prefix+"-thumb.jpg"
	keys := []string{displayKey, thumbKey}
	if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		for _, key := range keys {
			if err := enqueueCleanup(ctx, tx, key, false, 10*time.Minute); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return err
	}
	format := kind
	if kind == "heic" && extension == "heif" {
		format = "heif"
	}
	if claim.Staged {
		mediaType := "image/" + format
		if format == "jpg" {
			mediaType = "image/jpeg"
		}
		if err := a.publishOriginal(ctx, originalKey, input, mediaType, claim.Hash); err != nil {
			return err
		}
	}
	if err := a.putFile(ctx, displayKey, output.Display, "image/jpeg"); err != nil {
		return err
	}
	if err := a.putFile(ctx, thumbKey, output.Thumb, "image/jpeg"); err != nil {
		return err
	}
	for _, path := range []string{output.Display, output.Thumb} {
		info, err := os.Stat(path)
		if err != nil {
			return err
		}
		size += info.Size()
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForUpload(ctx, tx, claim.Event); err != nil {
			return err
		}
		var event string
		err := tx.QueryRow(ctx, `UPDATE photo SET status='PROCESSED',native_claim=NULL,native_lease_until=NULL,native_ready_at=NULL,
          "originalKey"=$3,"displayKey"=$4,"thumbKey"=$5,"sizeBytes"=$6,"placeholderDataUrl"=$7,native_original_format=$8,"lastError"=NULL,"updatedAt"=now()
          WHERE id=$1 AND native_claim=$2 AND native_lease_until>clock_timestamp() RETURNING "eventId"`,
			claim.ID, claim.Token, originalKey, displayKey, thumbKey, size, output.Placeholder, format).Scan(&event)
		if errors.Is(err, pgx.ErrNoRows) {
			return errPhotoSuperseded
		}
		if err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `UPDATE event SET "processedPhotoCount"="processedPhotoCount"+1 WHERE id=$1`, event); err != nil {
			return err
		}
		if err := recordUsage(ctx, tx, "upload_processed", claim.ID, event, originalBytes); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM pixshar_object_cleanup WHERE NOT prefix AND key=ANY($1)", keys); err != nil {
			return err
		}
		if claim.Staged {
			if err := enqueueCleanup(ctx, tx, claim.Source, false, 16*time.Minute); err != nil {
				return err
			}
			// A browser may still hold the admin PUT after a guest finishes first.
			adminStage := stagingKey(claim.Event, claim.ID, extension, "")
			if adminStage != claim.Source {
				if err := enqueueCleanup(ctx, tx, adminStage, false, 16*time.Minute); err != nil {
					return err
				}
			}
		}
		return a.scheduleArchives(ctx, tx, event, false)
	})
}

type photoVariants struct{ Display, Thumb, Placeholder string }

type imageDiagnostic struct {
	data      []byte
	truncated bool
}

func (d *imageDiagnostic) Write(data []byte) (int, error) {
	remaining := 16384 - len(d.data)
	d.truncated = d.truncated || len(data) > remaining
	d.data = append(d.data, data[:min(remaining, len(data))]...)
	return len(data), nil
}

func (d imageDiagnostic) pngShortRead() bool {
	// Older PNG coders report a short byte count before the generic read exception.
	short := false
	for line := range strings.SplitSeq(string(d.data), "\n") {
		message, source, _ := strings.Cut(line, " @ ")
		_, message, _ = strings.Cut(message, ": ")
		switch {
		case strings.HasPrefix(source, "warning/png.c/MagickPNGWarningHandler/"):
			var expected, found int
			_, err := fmt.Sscanf(message, "Expected %d bytes; found %d bytes", &expected, &found)
			short = err == nil && found >= 0 && found < expected
		case short && strings.HasPrefix(source, "error/png.c/MagickPNGErrorHandler/"):
			if strings.HasPrefix(message, "Read Exception `") {
				return true
			}
		}
	}
	return false
}

func (a *App) imageCommand(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, a.Tool, append([]string{"-limit", "memory", "96MiB", "-limit", "map", "96MiB", "-limit", "disk", "1GiB", "-limit", "thread", "1"}, args...)...)
	cmd.Env = append(os.Environ(), "MAGICK_TEMPORARY_PATH="+os.TempDir(), "LC_ALL=C")
	var diagnostic imageDiagnostic
	cmd.Stderr = &diagnostic
	output, err := cmd.Output()
	// An incomplete diagnostic could omit a resource or I/O failure after a decoder warning.
	if diagnostic.truncated {
		return nil, errors.New("image conversion diagnostic exceeded its limit")
	}
	var exit *exec.ExitError
	completed := err == nil || (errors.As(err, &exit) && exit.ExitCode() >= 0)
	diagnosticText := strings.ToLower(string(diagnostic.data))
	if ctx.Err() == nil && completed {
		for _, marker := range []string{"cache resources exhausted", "memory allocation failed", "resource limit", "disk limit", "no space left", "permission denied", "unable to open image", "input/output error"} {
			if strings.Contains(diagnosticText, marker) {
				return nil, fmt.Errorf("image conversion resource or I/O failure: %s", strings.TrimSpace(string(diagnostic.data)))
			}
		}
		if strings.Contains(diagnosticText, "premature end of jpeg file") ||
			strings.Contains(diagnosticText, "corrupt jpeg data: premature end of data segment") {
			return nil, fmt.Errorf("%w: truncated JPEG data", invalidImage)
		}
		if err != nil {
			for _, marker := range []string{"corrupt jpeg data", "insufficient image data", "improper image header", "corrupt image", "unexpected end-of-file", "invalid jpeg file structure", "bogus marker length", "unsupported marker", "crc error"} {
				if strings.Contains(diagnosticText, marker) {
					return nil, fmt.Errorf("%w: decoder rejected image", invalidImage)
				}
			}
			if diagnostic.pngShortRead() || (strings.Contains(diagnosticText, "no images defined") &&
				!strings.Contains(strings.TrimSpace(diagnosticText), "\n")) {
				return nil, fmt.Errorf("%w: %w", errNoDecodedImage, err)
			}
		}
	}
	if err != nil {
		return nil, fmt.Errorf("image conversion failed: %w", err)
	}
	return output, nil
}

func (a *App) inspectPhoto(ctx context.Context, input string) (string, error) {
	// Prefix the decoder from magic bytes to keep ImageMagick away from document and delegate formats.
	f, err := os.Open(input)
	if err != nil {
		return "", err
	}
	var head [32]byte
	n, err := io.ReadFull(f, head[:])
	f.Close()
	if err != nil {
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			return "", err
		}
		if n < 16 {
			return "", fmt.Errorf("%w: image header is truncated", invalidImage)
		}
	}
	kind := ""
	switch {
	case bytes.HasPrefix(head[:], []byte{0xff, 0xd8, 0xff}):
		kind = "jpg"
	case bytes.HasPrefix(head[:], []byte{0x89, 'P', 'N', 'G', 13, 10, 26, 10}):
		kind = "png"
	case string(head[:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		kind = "webp"
	case string(head[4:8]) == "ftyp" && strings.Contains("heic heix hevc hevx heim heis mif1 msf1", string(head[8:12])):
		kind = "heic"
	default:
		return "", fmt.Errorf("%w: unsupported image format", invalidImage)
	}
	dimensions, err := a.imageCommand(ctx, "-ping", kind+":"+input+"[0]", "-format", "%w %h", "info:")
	if err != nil {
		return "", confirmPhotoTruncation(err, kind, input)
	}
	fields := strings.Fields(string(dimensions))
	if len(fields) != 2 {
		return "", errors.New("invalid image dimensions")
	}
	width, widthErr := strconv.ParseInt(fields[0], 10, 64)
	height, heightErr := strconv.ParseInt(fields[1], 10, 64)
	if widthErr != nil || heightErr != nil {
		return "", errors.New("unreadable image dimensions")
	}
	if width <= 0 || height <= 0 || width > 16000 || height > 16000 {
		return "", fmt.Errorf("%w: invalid image dimensions", invalidImage)
	}
	return kind, nil
}

func (a *App) renderVariants(ctx context.Context, input, dir string) (photoVariants, error) {
	v := photoVariants{Display: filepath.Join(dir, "display.jpg"), Thumb: filepath.Join(dir, "thumb.jpg")}
	placeholder, err := a.imageCommand(ctx, input+"[0]", "-auto-orient", "-colorspace", "sRGB", "-background", "white", "-alpha", "remove",
		"-strip", "-resize", "1920x1920", "-quality", "85", "-write", v.Display,
		"-resize", "400x400", "-quality", "80", "-write", v.Thumb, "-resize", "20x20>", "-quality", "45", "jpeg:-")
	if err != nil {
		kind, path, _ := strings.Cut(input, ":")
		return v, confirmPhotoTruncation(err, kind, path)
	}
	v.Placeholder = "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(placeholder)
	return v, nil
}

func (a *App) putFile(ctx context.Context, key, path, mediaType string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return err
	}
	_, err = a.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &key, Body: file, ContentLength: aws.Int64(stat.Size()), ContentType: &mediaType})
	return err
}

func (a *App) probeUploads(ctx context.Context) error {
	var event string
	var photo uploadPhoto
	var updated, lease time.Time
	var putExpiry *time.Time
	// Judged before the object is read: a file that arrives during the read must not be lost.
	var expired bool
	err := a.DB.QueryRow(ctx, `WITH next AS (
        SELECT id FROM photo WHERE status='PENDING' AND native_ready_at IS NULL AND native_probe_at<=now()
        AND NOT EXISTS (SELECT 1 FROM pixshar_album_purchase a WHERE a.event_id=photo."eventId" AND a.payment_hold_reason IS NOT NULL)
        ORDER BY native_probe_at,id FOR UPDATE SKIP LOCKED LIMIT 1
        ) UPDATE photo p SET native_probe_at=clock_timestamp()+interval '2 minutes' FROM next WHERE p.id=next.id
        RETURNING p.id,p."eventId",p."updatedAt",p.native_probe_at,p.native_put_expires_at,
            COALESCE(p.native_put_expires_at,p."updatedAt"+interval '15 minutes 30 seconds')+interval '1 minute'<=statement_timestamp()::timestamp,
            p."originalKey",p.native_upload_key,COALESCE(p."fileHash",''),p.native_expected_size`).
		Scan(&photo.ID, &event, &updated, &lease, &putExpiry, &expired,
			&photo.Original, &photo.Staging, &photo.Hash, &photo.Expected)
	if err != nil {
		return err
	}
	key := photo.Original
	if photo.Staging != nil {
		key = *photo.Staging
	}
	p, err := completionForKey(event, "", photo, key)
	if err == nil {
		err = a.verifyUpload(ctx, p, false)
	}
	checkErr := err
	unsent := false
	if expired && errors.Is(checkErr, uploadUnsent) {
		// A reservation can adopt an older failed photo whose original is still stored.
		size, err := a.objectSize(ctx, photo.Original)
		if err != nil {
			checkErr = err
		}
		unsent = err == nil && size == 0
	}
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	const claimFilter = `WHERE id=$1 AND status='PENDING' AND native_ready_at IS NULL AND "updatedAt"=$2
        AND native_probe_at=$3 AND native_probe_at>clock_timestamp() AND native_put_expires_at IS NOT DISTINCT FROM $4
        AND "originalKey"=$5 AND native_upload_key IS NOT DISTINCT FROM $6
        AND COALESCE("fileHash",'')=$7 AND native_expected_size IS NOT DISTINCT FROM $8`
	const ungranted = ` AND NOT EXISTS (SELECT 1 FROM pixshar_guest_upload g WHERE g.photo_id=photo.id)`
	args := []any{photo.ID, updated, lease, putExpiry, photo.Original, photo.Staging, photo.Hash, photo.Expected}
	var retryCause error
	err = pgx.BeginFunc(finish, a.DB, func(tx pgx.Tx) error {
		lockErr := lockAlbumForUpload(finish, tx, event)
		inventoryBlocked := errors.Is(lockErr, errInventoryBlocked)
		if lockErr != nil && !inventoryBlocked {
			if errors.Is(lockErr, errAlbumInactive) || errors.Is(lockErr, errPaymentHold) || errors.Is(lockErr, pgx.ErrNoRows) {
				return nil
			}
			return lockErr
		}
		if checkErr == nil {
			if inventoryBlocked {
				return nil
			}
			_, err := tx.Exec(finish, `UPDATE photo SET native_ready_at=now() `+claimFilter, args...)
			return err
		}
		// A bad expired PUT can itself cause inventory drift. Retire it without admitting valid media.
		var rejected uploadProblem
		if errors.As(checkErr, &rejected) {
			checkErr = nil
			if unsent {
				tag, err := tx.Exec(finish, `DELETE FROM photo `+claimFilter+ungranted+` AND native_received_at IS NULL`, args...)
				if err != nil {
					return err
				}
				if tag.RowsAffected() != 0 {
					return enqueueCleanup(finish, tx, event+"/"+photo.ID+"/", true, 16*time.Minute)
				}
			}
			if expired {
				tag, err := tx.Exec(finish, `UPDATE photo SET status='FAILED',"lastError"=$9,"updatedAt"=now() `+
					claimFilter+ungranted, append(args, incompleteUploadMessage)...)
				if err != nil || tag.RowsAffected() != 0 {
					return err
				}
			}
		}
		if inventoryBlocked {
			return nil
		}
		retryCause = checkErr
		_, err := tx.Exec(finish, `UPDATE photo SET native_probe_at=clock_timestamp()+interval '30 seconds' `+claimFilter, args...)
		return err
	})
	return errors.Join(retryCause, err)
}

func (a *App) cleanObjects(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var key string
		var prefix bool
		err := tx.QueryRow(ctx, `SELECT c.key,c.prefix FROM pixshar_object_cleanup c WHERE c.scheduled_at<=now()
            AND (c.prefix OR NOT EXISTS (SELECT 1 FROM pixshar_guest_upload g WHERE g.object_key=c.key))
            ORDER BY scheduled_at FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&key, &prefix)
		if err != nil {
			return err
		}
		deferred, err := deferStagingCleanup(ctx, tx, key, prefix)
		if err != nil || deferred {
			return err
		}
		if prefix {
			err = a.deletePrefix(ctx, key)
		} else {
			_, err = a.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &key})
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM pixshar_staging_reservation
			WHERE (NOT $2 AND object_key=$1) OR ($2 AND left(object_key,length($1))=$1)`, key, prefix); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "DELETE FROM pixshar_object_cleanup WHERE key=$1 AND prefix=$2", key, prefix)
		return err
	})
}

func deferStagingCleanup(ctx context.Context, tx pgx.Tx, key string, prefix bool) (bool, error) {
	rows, err := tx.Query(ctx, `SELECT s.grant_until,clock_timestamp(),
		EXISTS(SELECT 1 FROM photo p WHERE p.id=s.photo_id AND p.status IN ('PENDING','PROCESSING') AND p.native_upload_key=s.object_key)
		FROM pixshar_staging_reservation s
		WHERE (NOT $2 AND s.object_key=$1) OR ($2 AND left(s.object_key,length($1))=$1)
		ORDER BY s.object_key FOR UPDATE OF s`, key, prefix)
	if err != nil {
		return false, err
	}
	var deferUntil time.Time
	for rows.Next() {
		var grantUntil, now time.Time
		var inUse bool
		if err := rows.Scan(&grantUntil, &now, &inUse); err != nil {
			rows.Close()
			return false, err
		}
		if grantUntil.After(now) && grantUntil.After(deferUntil) {
			deferUntil = grantUntil
		}
		if inUse && now.Add(time.Minute).After(deferUntil) {
			deferUntil = now.Add(time.Minute)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil || deferUntil.IsZero() {
		return false, err
	}
	_, err = tx.Exec(ctx, `UPDATE pixshar_object_cleanup SET scheduled_at=greatest(scheduled_at,$3)
		WHERE key=$1 AND prefix=$2`, key, prefix, deferUntil)
	return true, err
}

func (a *App) publishOriginal(ctx context.Context, key, path, mediaType, digest string) error {
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return err
	}
	_, err = a.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &key, Body: file, ContentLength: aws.Int64(info.Size()),
		ContentType: &mediaType, IfNoneMatch: aws.String("*")})
	if err == nil {
		return nil
	}
	var api smithy.APIError
	if !errors.As(err, &api) || api.ErrorCode() != "PreconditionFailed" {
		return err
	}
	existing, err := a.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &key})
	if err != nil {
		return err
	}
	defer existing.Body.Close()
	hash := sha256.New()
	n, err := io.Copy(hash, io.LimitReader(existing.Body, maxPhotoBytes+1))
	if err != nil {
		return err
	}
	if n != info.Size() || hex.EncodeToString(hash.Sum(nil)) != digest {
		return errors.New("existing original does not match expected bytes")
	}
	return nil
}
