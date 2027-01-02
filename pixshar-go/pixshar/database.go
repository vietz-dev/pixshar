package pixshar

import (
	"context"
	"embed"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

var baseline = []string{
	"20260626134925_init",
	"20260627000000_add_photo_size_bytes",
	"20260627000001_remove_photo_queue_cols",
	"20260702214417_add_placeholder_data_url",
	"20260703000000_add_event_password",
	"20260703072134_multi_part_archive",
	"20260705000000_incremental_archive_parts",
	"20260710000000_download_job_quality",
}

//go:embed migrations/*/migration.sql
var migrationFiles embed.FS

func (a *App) Migrate(ctx context.Context) error {
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(651839401)"); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass('public.event') IS NOT NULL").Scan(&exists); err != nil {
			return err
		}
		if !exists {
			for _, name := range baseline {
				body, err := migrationFiles.ReadFile("migrations/" + name + "/migration.sql")
				if err != nil {
					return err
				}
				if _, err := tx.Exec(ctx, string(body), pgx.QueryExecModeSimpleProtocol); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
			}
		}
		_, err := tx.Exec(ctx, `
            ALTER TABLE "user" ADD COLUMN IF NOT EXISTS native_role text NOT NULL DEFAULT 'ADMIN';
            ALTER TABLE event ADD COLUMN IF NOT EXISTS native_gallery_password_version bigint NOT NULL DEFAULT 0;
            ALTER TABLE event ADD COLUMN IF NOT EXISTS "guestNameRequired" boolean NOT NULL DEFAULT false;
            ALTER TABLE event ADD COLUMN IF NOT EXISTS native_entitlement_required boolean NOT NULL DEFAULT false;
            CREATE INDEX IF NOT EXISTS pixshar_event_owner_created ON event("createdById", "createdAt" DESC);
            CREATE TABLE IF NOT EXISTS pixshar_album_purchase (
                id text PRIMARY KEY,
                event_id text UNIQUE REFERENCES event(id) ON DELETE SET NULL,
                offer_id text NOT NULL, offer_version integer NOT NULL CHECK (offer_version > 0),
                currency text NOT NULL CHECK (currency = 'EUR'), gross_cents integer NOT NULL CHECK (gross_cents > 0),
                original_bytes bigint NOT NULL CHECK (original_bytes > 0), term_days integer NOT NULL CHECK (term_days IN (90,365)),
                created_at timestamptz NOT NULL DEFAULT now(), paid_at timestamptz, expires_at timestamptz,
                CHECK ((paid_at IS NULL AND expires_at IS NULL) OR
                    (paid_at IS NOT NULL AND expires_at = paid_at + term_days * interval '24 hours'))
            );
            ALTER TABLE pixshar_album_purchase ADD COLUMN IF NOT EXISTS purge_started_at timestamptz,
                ADD COLUMN IF NOT EXISTS purge_next_at timestamptz, ADD COLUMN IF NOT EXISTS purge_completed_at timestamptz,
                ADD COLUMN IF NOT EXISTS deleted_album_prefix text,
                ADD COLUMN IF NOT EXISTS payment_hold_reason text CHECK (payment_hold_reason IN ('failed','refunded','disputed'));
            CREATE INDEX IF NOT EXISTS pixshar_album_purge_due ON pixshar_album_purchase(expires_at,purge_next_at)
                WHERE paid_at IS NOT NULL AND purge_completed_at IS NULL;
            ALTER TABLE pixshar_album_purchase ADD COLUMN IF NOT EXISTS inventory_next_at timestamptz NOT NULL DEFAULT now(),
                ADD COLUMN IF NOT EXISTS inventory_checked_at timestamptz,
                ADD COLUMN IF NOT EXISTS inventory_original_bytes bigint NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS inventory_object_bytes bigint NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS inventory_multipart_bytes bigint NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS inventory_drift_count integer NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS inventory_blocked boolean NOT NULL DEFAULT false;
            CREATE INDEX IF NOT EXISTS pixshar_album_inventory_due ON pixshar_album_purchase(inventory_next_at)
                WHERE paid_at IS NOT NULL AND purge_completed_at IS NULL;
            CREATE TABLE IF NOT EXISTS pixshar_checkout_payment (
                id text PRIMARY KEY,
                purchase_id text NOT NULL REFERENCES pixshar_album_purchase(id) ON DELETE CASCADE,
                buyer_user_id text NOT NULL, buyer_email text NOT NULL,
                status text NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','paid','failed','cancelled','refunded','disputed')),
                currency text NOT NULL CHECK (currency = 'EUR'), gross_cents integer NOT NULL CHECK (gross_cents > 0),
                tax_basis text NOT NULL CHECK (length(trim(tax_basis)) > 0),
                ordered_at timestamptz NOT NULL DEFAULT now(),
                provider_session_id text UNIQUE, provider_payment_id text UNIQUE,
                created_at timestamptz NOT NULL DEFAULT now(), updated_at timestamptz NOT NULL DEFAULT now()
            );
            ALTER TABLE pixshar_checkout_payment ADD COLUMN IF NOT EXISTS checkout_url text,
                ADD COLUMN IF NOT EXISTS buyer_user_id text, ADD COLUMN IF NOT EXISTS buyer_email text,
                ADD COLUMN IF NOT EXISTS review_required boolean NOT NULL DEFAULT false, ADD COLUMN IF NOT EXISTS review_reason text,
                ADD COLUMN IF NOT EXISTS reconcile_next_at timestamptz NOT NULL DEFAULT now(),
                ADD COLUMN IF NOT EXISTS reconcile_claim text, ADD COLUMN IF NOT EXISTS reconcile_lease_until timestamptz,
                ADD COLUMN IF NOT EXISTS reconcile_paid_intent text,
                ADD COLUMN IF NOT EXISTS refunded_cents integer NOT NULL DEFAULT 0 CHECK (refunded_cents >= 0);
            CREATE INDEX IF NOT EXISTS pixshar_checkout_reconcile_due ON pixshar_checkout_payment(reconcile_next_at)
                WHERE status='pending' AND provider_session_id IS NOT NULL;
            CREATE INDEX IF NOT EXISTS pixshar_checkout_payment_purchase ON pixshar_checkout_payment(purchase_id);
            CREATE UNIQUE INDEX IF NOT EXISTS pixshar_checkout_payment_pending ON pixshar_checkout_payment(purchase_id) WHERE status='pending';
            CREATE TABLE IF NOT EXISTS pixshar_payment_notification (
                payment_id text NOT NULL REFERENCES pixshar_checkout_payment(id) ON DELETE CASCADE,
                kind text NOT NULL CHECK (kind IN ('paid','failed','cancelled','refunded','disputed')),
                next_attempt_at timestamptz NOT NULL DEFAULT now(), sent_at timestamptz,
                claim text, lease_until timestamptz, attempts integer NOT NULL DEFAULT 0,
                PRIMARY KEY(payment_id,kind)
            );
            CREATE INDEX IF NOT EXISTS pixshar_payment_notification_due ON pixshar_payment_notification(next_attempt_at) WHERE sent_at IS NULL;
            CREATE TABLE IF NOT EXISTS pixshar_stripe_capture (
                reference text PRIMARY KEY, payment_id text NOT NULL REFERENCES pixshar_checkout_payment(id) ON DELETE CASCADE,
                gross_cents integer NOT NULL CHECK (gross_cents > 0), currency text NOT NULL CHECK (currency='EUR'),
                recorded_at timestamptz NOT NULL DEFAULT now()
            );
            ALTER TABLE pixshar_stripe_capture ADD COLUMN IF NOT EXISTS refunded_cents integer NOT NULL DEFAULT 0 CHECK (refunded_cents >= 0);
            CREATE TABLE IF NOT EXISTS pixshar_stripe_dispute (
                id text PRIMARY KEY, payment_id text NOT NULL REFERENCES pixshar_checkout_payment(id) ON DELETE CASCADE,
                charge_id text NOT NULL, amount_cents integer NOT NULL CHECK (amount_cents > 0),
                currency text NOT NULL CHECK (currency='EUR'), status text NOT NULL, closed boolean NOT NULL DEFAULT false,
                updated_at timestamptz NOT NULL DEFAULT now()
            );
            CREATE TABLE IF NOT EXISTS pixshar_stripe_event (
                id text PRIMARY KEY, payment_id text NOT NULL REFERENCES pixshar_checkout_payment(id) ON DELETE CASCADE,
                event_type text NOT NULL, received_at timestamptz NOT NULL DEFAULT now()
            );
            CREATE TABLE IF NOT EXISTS pixshar_album_activation (
                purchase_id text PRIMARY KEY REFERENCES pixshar_album_purchase(id) ON DELETE RESTRICT,
                method text NOT NULL, reference text NOT NULL,
                verified_by text REFERENCES "user"(id) ON DELETE SET NULL, activated_at timestamptz NOT NULL,
                UNIQUE(method,reference)
            );
            CREATE TABLE IF NOT EXISTS pixshar_album_reminder (
                purchase_id text NOT NULL REFERENCES pixshar_album_purchase(id) ON DELETE CASCADE,
                days_before integer NOT NULL CHECK (days_before IN (30,7,1)), due_at timestamptz NOT NULL,
                next_attempt_at timestamptz NOT NULL, sent_at timestamptz, claim text, lease_until timestamptz,
                attempts integer NOT NULL DEFAULT 0, PRIMARY KEY(purchase_id,days_before)
            );
            CREATE INDEX IF NOT EXISTS pixshar_album_reminder_due ON pixshar_album_reminder(next_attempt_at)
                WHERE sent_at IS NULL;
            CREATE TABLE IF NOT EXISTS pixshar_original_reservation (
                photo_id text PRIMARY KEY REFERENCES photo(id) ON DELETE CASCADE,
                event_id text NOT NULL REFERENCES event(id) ON DELETE CASCADE,
                bytes bigint NOT NULL CHECK (bytes > 0)
            );
            ALTER TABLE pixshar_original_reservation ADD COLUMN IF NOT EXISTS reconcile_after timestamptz NOT NULL DEFAULT now(),
                ADD COLUMN IF NOT EXISTS usage_id bigint GENERATED ALWAYS AS IDENTITY;
            CREATE INDEX IF NOT EXISTS pixshar_original_reservation_event ON pixshar_original_reservation(event_id);
            CREATE TABLE IF NOT EXISTS pixshar_usage_fact (
                kind text NOT NULL CHECK (kind IN ('order','activation','quota_reserved','upload_processed','download_link','expiry','storage_original','storage_objects','storage_multipart')),
                source_id text NOT NULL, album_id text NOT NULL,
                units bigint NOT NULL CHECK (units >= 0), observed_at timestamptz NOT NULL DEFAULT clock_timestamp(),
                PRIMARY KEY(kind,source_id)
            );
            CREATE INDEX IF NOT EXISTS pixshar_usage_fact_album_time ON pixshar_usage_fact(album_id,observed_at);
            CREATE TABLE IF NOT EXISTS pixshar_usage_migration (name text PRIMARY KEY);
            -- Deletion of an album cannot revoke a signed PUT; retain these rows until the sweep.
            CREATE TABLE IF NOT EXISTS pixshar_staging_reservation (
                object_key text PRIMARY KEY, event_id text NOT NULL, photo_id text NOT NULL,
                bytes bigint NOT NULL CHECK (bytes > 0), grant_until timestamptz NOT NULL
            );
            CREATE INDEX IF NOT EXISTS pixshar_staging_reservation_event ON pixshar_staging_reservation(event_id);
            DROP INDEX IF EXISTS pixshar_verification_identifier_key;
            DELETE FROM verification a USING verification b
                WHERE a.identifier=b.identifier AND (a.identifier LIKE 'verify-email:%' OR a.identifier LIKE 'reset-password:%')
                  AND (a."updatedAt"<b."updatedAt" OR (a."updatedAt"=b."updatedAt" AND a.id<b.id));
            CREATE UNIQUE INDEX IF NOT EXISTS pixshar_hosted_verification_identifier_key ON verification(identifier)
                WHERE identifier LIKE 'verify-email:%' OR identifier LIKE 'reset-password:%';
            CREATE INDEX IF NOT EXISTS pixshar_verification_lookup ON verification(value, "expiresAt");
            ALTER TABLE photo ADD COLUMN IF NOT EXISTS native_ready_at timestamp,
                ADD COLUMN IF NOT EXISTS native_claim text,
                ADD COLUMN IF NOT EXISTS native_lease_until timestamp,
                ADD COLUMN IF NOT EXISTS native_expected_size integer,
                ADD COLUMN IF NOT EXISTS native_put_expires_at timestamp,
                ADD COLUMN IF NOT EXISTS native_upload_key text,
                ADD COLUMN IF NOT EXISTS native_probe_at timestamp,
                ADD COLUMN IF NOT EXISTS native_received_at timestamp,
                ADD COLUMN IF NOT EXISTS native_queue_entered_at timestamp,
                ADD COLUMN IF NOT EXISTS native_upload_id text,
                ADD COLUMN IF NOT EXISTS native_upload_position integer NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS native_file_name text,
                ADD COLUMN IF NOT EXISTS native_original_format text;
            DO $$ BEGIN
                IF NOT EXISTS (SELECT 1 FROM pixshar_usage_migration WHERE name='initial_backfill') THEN
                    INSERT INTO pixshar_usage_fact(kind,source_id,album_id,units,observed_at)
                        SELECT 'order',c.id,p.event_id,1,c.ordered_at FROM pixshar_checkout_payment c
                        JOIN pixshar_album_purchase p ON p.id=c.purchase_id WHERE p.event_id IS NOT NULL
                        ON CONFLICT(kind,source_id) DO NOTHING;
                    INSERT INTO pixshar_usage_fact(kind,source_id,album_id,units,observed_at)
                        SELECT 'activation',a.purchase_id,p.event_id,1,a.activated_at FROM pixshar_album_activation a
                        JOIN pixshar_album_purchase p ON p.id=a.purchase_id WHERE p.event_id IS NOT NULL
                        ON CONFLICT(kind,source_id) DO NOTHING;
                    INSERT INTO pixshar_usage_fact(kind,source_id,album_id,units,observed_at)
                        SELECT 'quota_reserved',r.usage_id::text,r.event_id,r.bytes,clock_timestamp()
                        FROM pixshar_original_reservation r ON CONFLICT(kind,source_id) DO NOTHING;
                    INSERT INTO pixshar_usage_fact(kind,source_id,album_id,units,observed_at)
                        SELECT 'expiry',id,event_id,1,purge_started_at FROM pixshar_album_purchase
                        WHERE event_id IS NOT NULL AND paid_at IS NOT NULL AND purge_started_at IS NOT NULL
                          AND expires_at<=purge_started_at ON CONFLICT(kind,source_id) DO NOTHING;
                    INSERT INTO pixshar_usage_fact(kind,source_id,album_id,units,observed_at)
                        SELECT 'upload_processed',id,"eventId",native_expected_size,"updatedAt" FROM photo
                        WHERE status='PROCESSED' AND native_expected_size IS NOT NULL AND native_expected_size>0
                        ON CONFLICT(kind,source_id) DO NOTHING;
                    INSERT INTO pixshar_usage_migration(name) VALUES('initial_backfill');
                END IF;
            END $$;
            ALTER TABLE download_job ADD COLUMN IF NOT EXISTS native_claim text,
                ADD COLUMN IF NOT EXISTS native_lease_until timestamp,
                ADD COLUMN IF NOT EXISTS native_revision bigint NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS native_dirty boolean NOT NULL DEFAULT false,
                ADD COLUMN IF NOT EXISTS native_last_index integer NOT NULL DEFAULT 0,
                ADD COLUMN IF NOT EXISTS native_queue_entered_at timestamp;
            CREATE OR REPLACE FUNCTION pixshar_track_photo_queue() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                IF NEW.status IN ('PENDING','PROCESSING') AND NEW.native_ready_at IS NOT NULL THEN
                    IF TG_OP='INSERT' OR OLD.native_queue_entered_at IS NULL THEN
                        NEW.native_queue_entered_at := now();
                    ELSE
                        NEW.native_queue_entered_at := OLD.native_queue_entered_at;
                    END IF;
                ELSE
                    NEW.native_queue_entered_at := NULL;
                END IF;
                RETURN NEW;
            END $$;
            DROP TRIGGER IF EXISTS pixshar_photo_queue_timestamp ON photo;
            CREATE TRIGGER pixshar_photo_queue_timestamp BEFORE INSERT OR UPDATE OF status,native_ready_at ON photo
                FOR EACH ROW EXECUTE FUNCTION pixshar_track_photo_queue();
            CREATE OR REPLACE FUNCTION pixshar_track_archive_queue() RETURNS trigger LANGUAGE plpgsql AS $$
            BEGIN
                IF NEW.status IN ('DEBOUNCING','QUEUED','BUILDING') THEN
                    IF TG_OP='INSERT' OR OLD.native_queue_entered_at IS NULL THEN
                        NEW.native_queue_entered_at := now();
                    ELSE
                        NEW.native_queue_entered_at := OLD.native_queue_entered_at;
                    END IF;
                ELSE
                    NEW.native_queue_entered_at := NULL;
                END IF;
                RETURN NEW;
            END $$;
            DROP TRIGGER IF EXISTS pixshar_archive_queue_timestamp ON download_job;
            CREATE TRIGGER pixshar_archive_queue_timestamp BEFORE INSERT OR UPDATE OF status ON download_job
                FOR EACH ROW EXECUTE FUNCTION pixshar_track_archive_queue();
            UPDATE photo SET native_queue_entered_at=COALESCE(native_ready_at,"updatedAt")
                WHERE status IN ('PENDING','PROCESSING') AND native_ready_at IS NOT NULL AND native_queue_entered_at IS NULL;
            UPDATE download_job SET native_queue_entered_at=CASE WHEN status='DEBOUNCING'
                THEN COALESCE("debounceStartedAt","updatedAt") ELSE COALESCE("queuedAt","updatedAt") END
                WHERE status IN ('DEBOUNCING','QUEUED','BUILDING') AND native_queue_entered_at IS NULL;
            UPDATE download_job j SET native_last_index=greatest(j.native_last_index,
                (SELECT max("partIndex") FROM download_archive_part WHERE "jobId"=j.id));
            CREATE INDEX IF NOT EXISTS pixshar_media_schedule ON photo(native_ready_at,native_lease_until)
                WHERE status IN ('PENDING','PROCESSING');
            CREATE INDEX IF NOT EXISTS pixshar_upload_probe ON photo(native_probe_at)
                WHERE status='PENDING' AND native_ready_at IS NULL;
            CREATE TABLE IF NOT EXISTS pixshar_guest_upload (
                photo_id text NOT NULL REFERENCES photo(id) ON DELETE CASCADE,
                guest text NOT NULL, object_key text NOT NULL,
                probe_at timestamp NOT NULL, expires_at timestamp NOT NULL,
                PRIMARY KEY(photo_id,guest));
            ALTER TABLE pixshar_guest_upload ADD COLUMN IF NOT EXISTS put_expires_at timestamp,
                ADD COLUMN IF NOT EXISTS photographer_name text,
                ADD COLUMN IF NOT EXISTS attempt text NOT NULL DEFAULT '';
            DO $$ BEGIN
                IF EXISTS (SELECT 1 FROM pg_constraint WHERE conrelid='pixshar_guest_upload'::regclass
                    AND contype='p' AND array_length(conkey,1)=2) THEN
                    ALTER TABLE pixshar_guest_upload DROP CONSTRAINT pixshar_guest_upload_pkey;
                    ALTER TABLE pixshar_guest_upload ADD PRIMARY KEY(photo_id,guest,attempt);
                END IF;
            END $$;
            CREATE INDEX IF NOT EXISTS pixshar_guest_upload_probe ON pixshar_guest_upload(probe_at);
            CREATE INDEX IF NOT EXISTS pixshar_guest_upload_object ON pixshar_guest_upload(object_key);
            CREATE INDEX IF NOT EXISTS pixshar_guest_upload_expiry ON pixshar_guest_upload(expires_at);
            CREATE TABLE IF NOT EXISTS pixshar_archive_privacy (
                id text PRIMARY KEY, event_id text NOT NULL REFERENCES event(id) ON DELETE CASCADE,
                photo_ids text[] NOT NULL);
            CREATE INDEX IF NOT EXISTS pixshar_archive_privacy_event ON pixshar_archive_privacy(event_id);
            CREATE TABLE IF NOT EXISTS pixshar_object_cleanup (
                key text NOT NULL,prefix boolean NOT NULL DEFAULT false,
                scheduled_at timestamp NOT NULL DEFAULT now(), PRIMARY KEY(key,prefix));
        `, pgx.QueryExecModeSimpleProtocol)
		return err
	})
}

func (a *App) Seed(ctx context.Context) error {
	if a.AdminEmail == "" || a.AdminPassword == "" {
		return errors.New("ADMIN_EMAIL and ADMIN_PASSWORD required")
	}
	hash, err := a.hash(ctx, a.AdminPassword)
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var id string
		err := tx.QueryRow(ctx, `INSERT INTO "user"(id,email,"emailVerified",name,native_role,"createdAt","updatedAt")
            VALUES ($1,lower($2),true,'Admin','ADMIN',now(),now()) ON CONFLICT(email) DO NOTHING RETURNING id`, ID(), a.AdminEmail).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			var role string
			if err := tx.QueryRow(ctx, `SELECT native_role FROM "user" WHERE email=lower($1) FOR UPDATE`, a.AdminEmail).Scan(&role); err != nil {
				return err
			}
			if role != "ADMIN" {
				return errors.New("ADMIN_EMAIL belongs to an existing non-admin account; refusing to promote")
			}
			return nil
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO account(id,"userId","accountId","providerId",password,"createdAt","updatedAt")
            VALUES ($1,$2,$2,'credential',$3,now(),now())`, ID(), id, hash)
		return err
	})
}

func (a *App) AdoptLegacy(ctx context.Context) (int64, int64, error) {
	var photos, archives int64
	err := pgx.BeginFunc(ctx, a.DB, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT to_regclass('pgboss.job') IS NOT NULL").Scan(&exists); err != nil {
			return err
		}
		if exists {
			tag, err := tx.Exec(ctx, `WITH scheduled AS (
                SELECT data->>'photoId' AS id,min(start_after) AS wake,max(retry_count) AS retries
                FROM pgboss.job WHERE name='photo-resize' AND state::text IN ('created','retry','active') GROUP BY 1)
                UPDATE photo p SET native_ready_at=greatest(now(),scheduled.wake),attempts=greatest(p.attempts,scheduled.retries),
                status='PENDING',native_lease_until=NULL FROM scheduled WHERE p.id=scheduled.id AND p.status IN ('PENDING','PROCESSING')
                AND p.native_claim IS NULL AND p.native_ready_at IS NULL`)
			if err != nil {
				return err
			}
			photos = tag.RowsAffected()
		}
		if _, err := tx.Exec(ctx, `UPDATE photo SET status='PENDING',native_probe_at=now()
          WHERE status IN ('PROCESSING','PENDING') AND native_ready_at IS NULL AND native_claim IS NULL`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE download_job SET status='QUEUED',"queuedAt"=now(),"heartbeatAt"=NULL
            WHERE status='BUILDING' AND native_claim IS NULL`)
		archives = tag.RowsAffected()
		return err
	})
	return photos, archives, err
}
