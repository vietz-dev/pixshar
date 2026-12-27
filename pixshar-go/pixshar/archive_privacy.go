package pixshar

import (
	"context"
	"errors"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/jackc/pgx/v5"
)

type archivePrivacyPart struct {
	id, key, status string
	photos, members int
	containsDeleted bool
}

func prepareArchivePrivacy(ctx context.Context, tx pgx.Tx, event string, deleted []string) (map[string]bool, []string, error) {
	rows, err := tx.Query(ctx, `SELECT p.id,p.key,p.status,p."photoCount",count(e."photoId")::int,
        COALESCE(bool_or(e."photoId"=ANY($2)),false)
        FROM download_archive_part p JOIN download_job j ON j.id=p."jobId"
        LEFT JOIN download_archive_part_entry e ON e."partId"=p.id
        WHERE j."eventId"=$1 GROUP BY p.id`, event, deleted)
	if err != nil {
		return nil, nil, err
	}
	parts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (archivePrivacyPart, error) {
		var p archivePrivacyPart
		err := row.Scan(&p.id, &p.key, &p.status, &p.photos, &p.members, &p.containsDeleted)
		return p, err
	})
	if err != nil {
		return nil, nil, err
	}
	keep := make(map[string]bool)
	var remove, stale []string
	for _, part := range parts {
		if part.key != "" && !validObjectKey(event, part.key) {
			return nil, nil, errors.New("archive key outside event scope")
		}
		if part.status == "READY" && part.members > 0 && part.photos == part.members && !part.containsDeleted {
			if part.key != "" {
				keep[part.key] = true
			}
			continue
		}
		stale = append(stale, part.id)
		if part.key != "" {
			remove = append(remove, part.key)
		}
	}
	for _, key := range remove {
		if keep[key] {
			return nil, nil, errors.New("archive key shared by conflicting parts")
		}
	}
	if len(stale) > 0 {
		if _, err := tx.Exec(ctx, `UPDATE download_archive_part SET key='',status='STALE',"updatedAt"=now() WHERE id=ANY($1)`, stale); err != nil {
			return nil, nil, err
		}
	}
	return keep, remove, nil
}

func (a *App) purgeArchiveObjects(ctx context.Context, event string, keep map[string]bool, remove []string) error {
	prefix := event + "/archive/"
	paginator := s3.NewListObjectsV2Paginator(a.S3, &s3.ListObjectsV2Input{Bucket: &a.Bucket, Prefix: &prefix})
	for paginator.HasMorePages() {
		page, err := paginator.NextPage(ctx)
		if err != nil {
			return err
		}
		var objects []types.ObjectIdentifier
		for _, object := range page.Contents {
			if object.Key == nil || !strings.HasPrefix(*object.Key, prefix) {
				return errors.New("archive listing outside event scope")
			}
			if !keep[*object.Key] {
				objects = append(objects, types.ObjectIdentifier{Key: object.Key})
			}
		}
		if len(objects) == 0 {
			continue
		}
		result, err := a.S3.DeleteObjects(ctx, &s3.DeleteObjectsInput{Bucket: &a.Bucket, Delete: &types.Delete{Objects: objects}})
		if err != nil {
			return err
		}
		if len(result.Errors) != 0 {
			return errors.New("S3 returned archive deletion errors")
		}
	}
	for _, key := range remove {
		if strings.HasPrefix(key, prefix) {
			continue
		}
		if _, err := a.S3.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &a.Bucket, Key: &key}); err != nil {
			return err
		}
	}
	return nil
}
