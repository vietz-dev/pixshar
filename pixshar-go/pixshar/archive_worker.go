package pixshar

import (
	"archive/zip"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/jackc/pgx/v5"
)

const maxArchiveBytes int64 = 4 << 30

func (a *App) scheduleArchives(ctx context.Context, tx pgx.Tx, event string, invalidate bool) error {
	for _, quality := range []string{"DISPLAY", "ORIGINAL"} {
		_, err := tx.Exec(ctx, `INSERT INTO download_job(id,"eventId",quality,status,"debounceUntil","debounceStartedAt","createdAt","updatedAt")
            VALUES ($1,$2,$3::text::"ArchiveQuality",'DEBOUNCING',now()+make_interval(secs=>$4),now(),now(),now())
            ON CONFLICT("eventId",quality) DO UPDATE SET
            status=CASE WHEN download_job.status='BUILDING' THEN download_job.status ELSE 'DEBOUNCING' END,
            native_revision=download_job.native_revision+CASE WHEN $6 THEN 1 ELSE 0 END,
            native_dirty=download_job.status='BUILDING',
            "debounceStartedAt"=CASE WHEN download_job.status='DEBOUNCING' THEN COALESCE(download_job."debounceStartedAt",now()) ELSE now() END,
            "debounceUntil"=least(excluded."debounceUntil",
                CASE WHEN download_job.status='DEBOUNCING' THEN COALESCE(download_job."debounceStartedAt",now()) ELSE now() END
                +make_interval(secs=>$5)), "failureReason"=NULL,"updatedAt"=now()`,
			ID(), event, quality, a.Debounce.Seconds(), a.DebounceMax.Seconds(), invalidate)
		if err != nil {
			return err
		}
	}
	return nil
}

type archiveJob struct {
	ID, Event, Quality, Token string
	Revision                  int64
	LastIndex                 int
}

type archiveProgressKey struct{}

type archiveProgressReader struct {
	io.Reader
	progress *atomic.Uint64
}

func (r archiveProgressReader) Read(data []byte) (int, error) {
	n, err := r.Reader.Read(data)
	if n > 0 && r.progress != nil {
		r.progress.Add(uint64(n))
	}
	return n, err
}

type archiveProgressReadSeeker struct {
	io.ReadSeeker
	progress *atomic.Uint64
}

func (r archiveProgressReadSeeker) Read(data []byte) (int, error) {
	n, err := r.ReadSeeker.Read(data)
	if n > 0 && r.progress != nil {
		r.progress.Add(uint64(n))
	}
	return n, err
}

func archiveProgress(ctx context.Context) *atomic.Uint64 {
	progress, _ := ctx.Value(archiveProgressKey{}).(*atomic.Uint64)
	return progress
}

func markArchiveProgress(ctx context.Context) {
	if progress := archiveProgress(ctx); progress != nil {
		progress.Add(1)
	}
}

type archivePhoto struct{ ID, Source, Credit, Name, Format string }
type archivePart struct {
	ID                     string
	Index                  int
	Key                    string
	Size                   int64
	Status, Signature      string
	Generation, PhotoCount int
	Members                []string
}
type archivePlan struct {
	Part   archivePart
	Photos []archivePhoto
}

func (a *App) archiveParts(ctx context.Context, job string) ([]archivePart, error) {
	rows, err := a.DB.Query(ctx, `SELECT p.id,p."partIndex",p.key,p."sizeBytes",p.status,p."membershipSig",p.generation,p."photoCount",
      ARRAY(SELECT "photoId" FROM download_archive_part_entry WHERE "partId"=p.id ORDER BY "photoId")
      FROM download_archive_part p WHERE p."jobId"=$1 ORDER BY p."partIndex"`, job)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (archivePart, error) {
		var p archivePart
		err := row.Scan(&p.ID, &p.Index, &p.Key, &p.Size, &p.Status, &p.Signature, &p.Generation, &p.PhotoCount, &p.Members)
		if err == nil {
			markArchiveProgress(ctx)
		}
		return p, err
	})
}

func (a *App) archivePartsVisible(ctx context.Context, job, event string) ([]archivePart, error) {
	rows, err := a.DB.Query(ctx, `SELECT p.id,p."partIndex",p.key,p."sizeBytes",p.status,p."membershipSig",p.generation,p."photoCount"
        FROM download_archive_part p WHERE p."jobId"=$1
        AND NOT EXISTS (SELECT 1 FROM pixshar_archive_privacy WHERE event_id=$2)
        ORDER BY p."partIndex"`, job, event)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (archivePart, error) {
		var p archivePart
		err := row.Scan(&p.ID, &p.Index, &p.Key, &p.Size, &p.Status, &p.Signature, &p.Generation, &p.PhotoCount)
		return p, err
	})
}

func (a *App) workArchive(ctx context.Context) error {
	job := archiveJob{Token: ID()}
	err := a.DB.QueryRow(ctx, `WITH next AS(
        SELECT id FROM download_job WHERE (status='QUEUED' OR (status='DEBOUNCING' AND "debounceUntil"<=now())
            OR (status='BUILDING' AND native_lease_until<=now()))
        AND EXISTS (SELECT 1 FROM event e WHERE e.id=download_job."eventId" AND
            (NOT e.native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
                WHERE p.event_id=e.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp())))
        ORDER BY COALESCE("queuedAt","debounceUntil","createdAt"),id FOR UPDATE SKIP LOCKED LIMIT 1
        ) UPDATE download_job j SET status='BUILDING',native_claim=$1,native_lease_until=now()+interval '2 minutes',
          native_dirty=false,"processedPhotos"=0,"uploadProgress"=0,"heartbeatAt"=now(),"updatedAt"=now()
        FROM next WHERE j.id=next.id RETURNING j.id,j."eventId",j.quality,j.native_revision,j.native_last_index`, job.Token).
		Scan(&job.ID, &job.Event, &job.Quality, &job.Revision, &job.LastIndex)
	if err != nil {
		return err
	}
	run, cancel := context.WithCancel(ctx)
	progress := &atomic.Uint64{}
	run = context.WithValue(run, archiveProgressKey{}, progress)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		ticker := time.NewTicker(20 * time.Second)
		defer ticker.Stop()
		var previous uint64
		for {
			select {
			case <-run.Done():
				return
			case <-ticker.C:
				current := progress.Load()
				check, stop := context.WithTimeout(run, 5*time.Second)
				active, err := a.renewArchiveLease(check, job, current != previous)
				stop()
				if err != nil || !active {
					cancel()
					return
				}
				previous = current
			}
		}
	}()
	err = a.buildArchive(run, job)
	cancel()
	<-finished
	finalCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer stop()
	var reason *string
	if err != nil {
		msg := "Archive build failed"
		reason = &msg
	}
	_, updateErr := a.DB.Exec(finalCtx, `UPDATE download_job SET
      status=CASE WHEN native_revision<>$3 OR native_dirty OR $4::text IS NOT NULL THEN 'DEBOUNCING'::"DownloadJobStatus"
          ELSE 'READY'::"DownloadJobStatus" END,
      "debounceUntil"=CASE WHEN $4::text IS NOT NULL THEN now()+interval '10 seconds' ELSE "debounceUntil" END,
      "failureReason"=CASE WHEN native_revision=$3 THEN $4 ELSE NULL END,
      "partCount"=(SELECT count(*) FROM download_archive_part WHERE "jobId"=$1 AND key<>''),
      "totalSizeBytes"=(SELECT COALESCE(sum("sizeBytes"),0) FROM download_archive_part WHERE "jobId"=$1 AND key<>''),
      "uploadProgress"=CASE WHEN native_revision=$3 AND NOT native_dirty AND $4 IS NULL THEN 100 ELSE 0 END,
      "processedPhotos"=CASE WHEN native_revision=$3 AND NOT native_dirty AND $4 IS NULL THEN "photoCount" ELSE 0 END,
      "updatedAt"=now(),native_claim=NULL,native_lease_until=NULL,native_dirty=false
      WHERE id=$1 AND native_claim=$2 AND native_lease_until>now()
      AND EXISTS (SELECT 1 FROM event e WHERE e.id=download_job."eventId" AND
          (NOT e.native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
              WHERE p.event_id=e.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp())))`, job.ID, job.Token, job.Revision, reason)
	return errors.Join(err, updateErr)
}

func (a *App) renewArchiveLease(ctx context.Context, job archiveJob, advanced bool) (bool, error) {
	tag, err := a.DB.Exec(ctx, `UPDATE download_job SET
        native_lease_until=CASE WHEN $4 THEN now()+interval '2 minutes' ELSE native_lease_until END,
        "heartbeatAt"=CASE WHEN $4 THEN now() ELSE "heartbeatAt" END
        WHERE id=$1 AND native_claim=$2 AND native_revision=$3 AND native_lease_until>clock_timestamp()
        AND EXISTS (SELECT 1 FROM event e WHERE e.id=download_job."eventId" AND
            (NOT e.native_entitlement_required OR EXISTS (SELECT 1 FROM pixshar_album_purchase p
                WHERE p.event_id=e.id AND p.paid_at IS NOT NULL AND p.expires_at>clock_timestamp())))`,
		job.ID, job.Token, job.Revision, advanced)
	return err == nil && tag.RowsAffected() == 1, err
}

func (p archivePhoto) entry(slug string) string {
	name := p.Credit
	if name == "" {
		name = "unknown"
	}
	return safeFilename(slug) + "/" + strings.ToLower(safeFilename(name)) + "/" + photoFile(p.Name, p.Format, safeFilename(p.ID), p.Source)
}

func (a *App) buildArchive(ctx context.Context, job archiveJob) error {
	var slug string
	if err := a.DB.QueryRow(ctx, "SELECT slug FROM event WHERE id=$1", job.Event).Scan(&slug); err != nil {
		return err
	}
	rows, err := a.DB.Query(ctx, `SELECT id,CASE WHEN $2='DISPLAY' THEN "displayKey" ELSE "originalKey" END,
        COALESCE("photographerName",''),COALESCE(native_file_name,''),
        CASE WHEN $2='DISPLAY' THEN 'jpg' ELSE COALESCE(native_original_format,'') END
        FROM photo WHERE "eventId"=$1 AND status='PROCESSED' ORDER BY "createdAt",native_upload_position,id`, job.Event, job.Quality)
	if err != nil {
		return err
	}
	photos, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (archivePhoto, error) {
		var p archivePhoto
		err := r.Scan(&p.ID, &p.Source, &p.Credit, &p.Name, &p.Format)
		if err == nil {
			markArchiveProgress(ctx)
		}
		return p, err
	})
	if err != nil {
		return err
	}
	markArchiveProgress(ctx)
	plans, err := a.planArchive(ctx, job, slug, photos)
	if err != nil {
		return err
	}
	if _, err := a.DB.Exec(ctx, `UPDATE download_job SET "photoCount"=$3 WHERE id=$1 AND native_claim=$2`, job.ID, job.Token, len(photos)); err != nil {
		return err
	}
	total, done := 0, 0
	for _, plan := range plans {
		total += len(plan.Photos)
	}
	for _, plan := range plans {
		if err := a.publishArchivePart(ctx, job, slug, plan); err != nil {
			return err
		}
		done += len(plan.Photos)
		if _, err := a.DB.Exec(ctx, `UPDATE download_job SET "processedPhotos"=$3,"uploadProgress"=$4,"updatedAt"=now()
            WHERE id=$1 AND native_claim=$2 AND native_revision=$5`, job.ID, job.Token, done, done*100/max(total, 1), job.Revision); err != nil {
			return err
		}
		markArchiveProgress(ctx)
	}
	return nil
}

func (a *App) planArchive(ctx context.Context, job archiveJob, slug string, photos []archivePhoto) ([]archivePlan, error) {
	parts, err := a.archiveParts(ctx, job.ID)
	if err != nil {
		return nil, err
	}
	lookup := make(map[string]archivePhoto, len(photos))
	for _, p := range photos {
		lookup[p.ID] = p
	}
	assigned := make(map[string]bool, len(photos))
	var plans []archivePlan
	index := job.LastIndex
	for _, part := range parts {
		markArchiveProgress(ctx)
		index = max(index, part.Index)
		plan := archivePlan{Part: part}
		for _, id := range part.Members {
			if photo, ok := lookup[id]; ok {
				plan.Photos = append(plan.Photos, photo)
				assigned[id] = true
			}
		}
		if part.Status != "READY" || part.Key == "" || len(plan.Photos) != len(part.Members) {
			plans = append(plans, plan)
		}
	}
	target := max(int64(1), min(a.PartBytes, maxArchiveBytes))
	target -= min(target/10, 4<<20)
	var pending []archivePhoto
	var size int64
	for _, photo := range photos {
		if assigned[photo.ID] {
			continue
		}
		if !validPhotoObjectKey(job.Event, photo.ID, photo.Source) {
			return nil, errors.New("invalid archive object scope")
		}
		bytes, err := a.objectSize(ctx, photo.Source)
		if err != nil {
			return nil, err
		}
		markArchiveProgress(ctx)
		if bytes <= 0 || bytes > maxPhotoBytes {
			return nil, errors.New("archive photo has invalid size")
		}
		weight := bytes + 512 + int64(2*len(photo.entry(slug)))
		if len(pending) > 0 && size+weight > target {
			index++
			plans = append(plans, archivePlan{Part: archivePart{Index: index}, Photos: pending})
			pending = nil
			size = 0
		}
		pending = append(pending, photo)
		size += weight
	}
	if len(pending) > 0 {
		plans = append(plans, archivePlan{Part: archivePart{Index: index + 1}, Photos: pending})
	}
	return plans, nil
}

func (a *App) publishArchivePart(ctx context.Context, job archiveJob, slug string, plan archivePlan) error {
	part := plan.Part
	newKey := ""
	var size int64
	if len(plan.Photos) > 0 {
		tmp, err := os.CreateTemp("", "pixshar-archive-*.zip")
		if err != nil {
			return err
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		if err := a.writeArchive(ctx, tmp, job.Event, slug, plan.Photos); err != nil {
			return err
		}
		info, err := tmp.Stat()
		if err != nil {
			return err
		}
		size = info.Size()
		newKey = fmt.Sprintf("%s/archive/%s-part-%d-g%d-%s.zip", job.Event, job.Quality, part.Index, part.Generation+1, job.Token)
		if err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error { return enqueueCleanup(ctx, tx, newKey, false, 30*time.Minute) }); err != nil {
			return err
		}
		if err := a.uploadArchive(ctx, tmp, newKey, size); err != nil {
			return err
		}
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if err := lockAlbumForMedia(ctx, tx, job.Event); err != nil {
			return err
		}
		var state int
		err := tx.QueryRow(ctx, `SELECT 1 FROM download_job WHERE id=$1 AND native_claim=$2 AND native_revision=$3 AND native_lease_until>clock_timestamp() FOR UPDATE`,
			job.ID, job.Token, job.Revision).Scan(&state)
		if errors.Is(err, pgx.ErrNoRows) {
			return context.Canceled
		}
		if err != nil {
			return err
		}
		var active bool
		if err := tx.QueryRow(ctx, "SELECT native_lease_until>clock_timestamp() FROM download_job WHERE id=$1", job.ID).Scan(&active); err != nil {
			return err
		}
		if !active {
			return context.Canceled
		}
		if part.Key != "" && validObjectKey(job.Event, part.Key) {
			if err := enqueueCleanup(ctx, tx, part.Key, false, time.Hour); err != nil {
				return err
			}
		}
		if newKey == "" {
			_, err := tx.Exec(ctx, "DELETE FROM download_archive_part WHERE id=$1", part.ID)
			return err
		}
		if part.ID == "" {
			part.ID = ID()
		}
		ids := make([]string, 0, len(plan.Photos))
		for _, photo := range plan.Photos {
			ids = append(ids, photo.ID)
		}
		slices.Sort(ids)
		digest := sha1.Sum([]byte(strings.Join(ids, ",")))
		err = tx.QueryRow(ctx, `INSERT INTO download_archive_part(id,"jobId","partIndex",key,"sizeBytes",status,"membershipSig",generation,"photoCount","createdAt","updatedAt")
            VALUES($1,$2,$3,$4,$5,'READY',$6,$7,$8,now(),now()) ON CONFLICT("jobId","partIndex") DO UPDATE SET
            key=excluded.key,"sizeBytes"=excluded."sizeBytes",status='READY',"membershipSig"=excluded."membershipSig",
            generation=excluded.generation,"photoCount"=excluded."photoCount","updatedAt"=now() RETURNING id`,
			part.ID, job.ID, part.Index, newKey, size, hex.EncodeToString(digest[:]), part.Generation+1, len(ids)).Scan(&part.ID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM download_archive_part_entry WHERE "partId"=$1`, part.ID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO download_archive_part_entry(id,"partId","photoId")
            SELECT md5($1 || photo),$1,photo FROM unnest($2::text[]) photo`, part.ID, ids)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "DELETE FROM pixshar_object_cleanup WHERE key=$1 AND NOT prefix", newKey); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE download_job SET native_last_index=greatest(native_last_index,$2) WHERE id=$1", job.ID, part.Index)
		return err
	})
}

func (a *App) writeArchive(ctx context.Context, file io.Writer, event, slug string, photos []archivePhoto) error {
	archive := zip.NewWriter(file)
	var raw int64
	for _, photo := range photos {
		if !validPhotoObjectKey(event, photo.ID, photo.Source) {
			return errors.New("invalid archive object scope")
		}
		member, err := archive.CreateHeader(&zip.FileHeader{Name: photo.entry(slug), Method: zip.Store})
		if err != nil {
			return err
		}
		object, err := a.S3.GetObject(ctx, &s3.GetObjectInput{Bucket: &a.Bucket, Key: &photo.Source})
		if err != nil {
			return err
		}
		n, err := io.Copy(member, io.LimitReader(archiveProgressReader{Reader: object.Body, progress: archiveProgress(ctx)}, min(maxPhotoBytes, maxArchiveBytes-raw)+1))
		err = errors.Join(err, object.Body.Close())
		if err != nil {
			return err
		}
		raw += n
		if n > maxPhotoBytes || raw > maxArchiveBytes {
			return errors.New("archive spool size limit exceeded")
		}
	}
	return archive.Close()
}

func (a *App) uploadArchive(ctx context.Context, file *os.File, key string, size int64) error {
	const chunk = 16 << 20
	if size <= chunk {
		body := archiveProgressReadSeeker{ReadSeeker: io.NewSectionReader(file, 0, size), progress: archiveProgress(ctx)}
		_, err := a.S3.PutObject(ctx, &s3.PutObjectInput{Bucket: &a.Bucket, Key: &key, Body: body, ContentLength: aws.Int64(size), ContentType: aws.String("application/zip")})
		return err
	}
	multipart, err := a.S3.CreateMultipartUpload(ctx, &s3.CreateMultipartUploadInput{Bucket: &a.Bucket, Key: &key, ContentType: aws.String("application/zip")})
	if err != nil {
		return err
	}
	complete := false
	defer func() {
		if !complete {
			cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
			defer stop()
			_, _ = a.S3.AbortMultipartUpload(cleanup, &s3.AbortMultipartUploadInput{Bucket: &a.Bucket, Key: &key, UploadId: multipart.UploadId})
		}
	}()
	var parts []types.CompletedPart
	for start := int64(0); start < size; start += chunk {
		length := min(chunk, size-start)
		number := aws.Int32(int32(len(parts) + 1))
		body := archiveProgressReadSeeker{ReadSeeker: io.NewSectionReader(file, start, length), progress: archiveProgress(ctx)}
		uploaded, err := a.S3.UploadPart(ctx, &s3.UploadPartInput{Bucket: &a.Bucket, Key: &key, UploadId: multipart.UploadId,
			PartNumber: number, ContentLength: &length, Body: body})
		if err != nil {
			return err
		}
		parts = append(parts, types.CompletedPart{PartNumber: number, ETag: uploaded.ETag})
	}
	_, err = a.S3.CompleteMultipartUpload(ctx, &s3.CompleteMultipartUploadInput{
		Bucket: &a.Bucket, Key: &key, UploadId: multipart.UploadId, MultipartUpload: &types.CompletedMultipartUpload{Parts: parts}})
	complete = err == nil
	return err
}
