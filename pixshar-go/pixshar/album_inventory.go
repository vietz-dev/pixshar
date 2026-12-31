package pixshar

import (
	"context"
	"errors"
	"math"
	"strings"

	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/jackc/pgx/v5"
)

type albumInventory struct {
	latest         map[string]int64
	objectBytes    int64
	multipartBytes int64
}

func addInventoryBytes(total *int64, size *int64) error {
	if size == nil || *size < 0 || *total > math.MaxInt64-*size {
		return errors.New("storage returned an invalid object size")
	}
	*total += *size
	return nil
}

func (a *App) readAlbumInventory(ctx context.Context, prefix string, tracked map[string]bool) (albumInventory, error) {
	result := albumInventory{latest: make(map[string]int64)}
	versions := s3.NewListObjectVersionsPaginator(a.S3, &s3.ListObjectVersionsInput{Bucket: &a.Bucket, Prefix: &prefix})
	for versions.HasMorePages() {
		page, err := versions.NextPage(ctx)
		if err != nil {
			return result, err
		}
		for _, version := range page.Versions {
			if version.Key == nil || !strings.HasPrefix(*version.Key, prefix) {
				return result, errors.New("storage returned an object outside the album")
			}
			if err := addInventoryBytes(&result.objectBytes, version.Size); err != nil {
				return result, err
			}
			if version.IsLatest != nil && *version.IsLatest && tracked[*version.Key] {
				result.latest[*version.Key] = *version.Size
			}
		}
	}
	// Silo omits matching multipart uploads when Prefix is set; filter the full listing instead.
	uploads := s3.NewListMultipartUploadsPaginator(a.S3, &s3.ListMultipartUploadsInput{Bucket: &a.Bucket})
	for uploads.HasMorePages() {
		page, err := uploads.NextPage(ctx)
		if err != nil {
			return result, err
		}
		for _, upload := range page.Uploads {
			if upload.Key == nil || upload.UploadId == nil {
				return result, errors.New("storage returned an invalid multipart upload")
			}
			if !strings.HasPrefix(*upload.Key, prefix) {
				continue
			}
			parts := s3.NewListPartsPaginator(a.S3, &s3.ListPartsInput{Bucket: &a.Bucket, Key: upload.Key, UploadId: upload.UploadId})
			for parts.HasMorePages() {
				page, err := parts.NextPage(ctx)
				if err != nil {
					return result, err
				}
				for _, part := range page.Parts {
					if err := addInventoryBytes(&result.multipartBytes, part.Size); err != nil {
						return result, err
					}
				}
			}
		}
	}
	return result, nil
}

func (a *App) reconcileAlbumInventory(ctx context.Context) error {
	var operationErr error
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var purchase, event string
		err := tx.QueryRow(ctx, `SELECT p.id,e.id FROM event e JOIN pixshar_album_purchase p ON p.event_id=e.id
			WHERE e.native_entitlement_required AND p.paid_at IS NOT NULL AND p.purge_completed_at IS NULL
			AND p.inventory_next_at<=clock_timestamp() ORDER BY p.inventory_next_at,p.id
			FOR UPDATE OF e SKIP LOCKED LIMIT 1`).Scan(&purchase, &event)
		if err != nil {
			return err
		}
		operationErr = a.reconcileAlbumInventoryLocked(ctx, tx, purchase, event)
		if operationErr != nil {
			_, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_blocked=true,
				inventory_next_at=clock_timestamp()+interval '5 minutes' WHERE id=$1`, purchase)
			return err
		}
		return nil
	})
	return errors.Join(err, operationErr)
}

func (a *App) reconcileDeletedAlbumInventory(ctx context.Context) error {
	var operationErr error
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var purchase, prefix string
		err := tx.QueryRow(ctx, `SELECT id,deleted_album_prefix FROM pixshar_album_purchase
			WHERE event_id IS NULL AND deleted_album_prefix IS NOT NULL AND paid_at IS NOT NULL AND purge_completed_at IS NULL
			AND inventory_next_at<=clock_timestamp() ORDER BY inventory_next_at,id FOR UPDATE SKIP LOCKED LIMIT 1`).Scan(&purchase, &prefix)
		if err != nil {
			return err
		}
		event := strings.TrimSuffix(prefix, "/")
		if prefix != event+"/" {
			operationErr = errors.New("invalid deleted album inventory scope")
		} else {
			operationErr = a.reconcileAlbumInventoryLocked(ctx, tx, purchase, event)
		}
		if operationErr != nil {
			_, err := tx.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_blocked=true,
				inventory_next_at=clock_timestamp()+interval '5 minutes' WHERE id=$1`, purchase)
			return err
		}
		return nil
	})
	return errors.Join(err, operationErr)
}

func (a *App) reconcileAlbumInventoryLocked(ctx context.Context, tx pgx.Tx, purchase, event string) error {
	if !validPhotoObjectKey(event, "scope", event+"/scope/check") {
		return errors.New("invalid album inventory scope")
	}
	type expectedOriginal struct {
		photo, key       string
		expected, ledger *int64
	}
	rows, err := tx.Query(ctx, `SELECT p.id,p."originalKey",p.native_expected_size,r.bytes FROM photo p
		LEFT JOIN pixshar_original_reservation r ON r.photo_id=p.id AND r.event_id=p."eventId"
		WHERE p."eventId"=$1 AND p.status='PROCESSED'`, event)
	if err != nil {
		return err
	}
	originals, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (expectedOriginal, error) {
		var item expectedOriginal
		err := row.Scan(&item.photo, &item.key, &item.expected, &item.ledger)
		return item, err
	})
	if err != nil {
		return err
	}
	rows, err = tx.Query(ctx, `SELECT object_key,bytes FROM pixshar_staging_reservation WHERE event_id=$1 ORDER BY object_key FOR UPDATE`, event)
	if err != nil {
		return err
	}
	staging := make(map[string]int64)
	for rows.Next() {
		var key string
		var size int64
		if err := rows.Scan(&key, &size); err != nil {
			rows.Close()
			return err
		}
		staging[key] = size
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	tracked := make(map[string]bool, len(originals)+len(staging))
	for _, original := range originals {
		tracked[original.key] = true
	}
	for key := range staging {
		tracked[key] = true
	}
	inventory, err := a.readAlbumInventory(ctx, event+"/", tracked)
	if err != nil {
		return err
	}
	var originalBytes int64
	drift := 0
	for _, original := range originals {
		actual, exists := inventory.latest[original.key]
		if !validPhotoObjectKey(event, original.photo, original.key) || original.expected == nil || original.ledger == nil ||
			*original.expected != *original.ledger || !exists || actual != *original.expected {
			drift++
		}
		if exists {
			if err := addInventoryBytes(&originalBytes, &actual); err != nil {
				return err
			}
		}
	}
	for key, expected := range staging {
		if actual, exists := inventory.latest[key]; exists && actual != expected {
			drift++
		}
	}
	_, err = tx.Exec(ctx, `UPDATE pixshar_album_purchase SET inventory_checked_at=clock_timestamp(),
		inventory_next_at=clock_timestamp()+interval '1 hour',inventory_original_bytes=$2,
		inventory_object_bytes=$3,inventory_multipart_bytes=$4,inventory_drift_count=$5,inventory_blocked=$5>0 WHERE id=$1`,
		purchase, originalBytes, inventory.objectBytes, inventory.multipartBytes, drift)
	if err != nil {
		return err
	}
	sample := ID()
	for _, item := range []struct {
		kind  string
		bytes int64
	}{
		{"storage_original", originalBytes},
		{"storage_objects", inventory.objectBytes},
		{"storage_multipart", inventory.multipartBytes},
	} {
		if err := recordUsage(ctx, tx, item.kind, sample, event, item.bytes); err != nil {
			return err
		}
	}
	return nil
}
