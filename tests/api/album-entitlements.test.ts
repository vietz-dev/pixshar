import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { PutObjectCommand } from "@aws-sdk/client-s3";
import { afterAll, beforeAll, describe, expect, it } from "vitest";
import {
  API,
  S3_BUCKET,
  authedFetch,
  createEvent,
  signInAdmin,
  testS3,
  unlockGallery,
  type TestEvent,
} from "./helpers.js";

function albumSQL(album: TestEvent, statement: string) {
  const project = process.env.PIXSHAR_CI_PROJECT;
  if (!project || !/^[a-z0-9_-]+$/.test(project) || !/^[a-z0-9]+$/.test(album.id)) {
    throw new Error("A disposable Compose project and album are required");
  }
  execFileSync("docker", [
    "compose",
    "-p",
    project,
    "-f",
    "tests/ci-compose.yml",
    "exec",
    "-T",
    "postgres",
    "psql",
    "-U",
    "pixshar",
    "-d",
    "pixshar_app_check",
    "-X",
    "-q",
    "-v",
    "ON_ERROR_STOP=1",
    "-c",
    statement,
  ]);
}

async function removeAlbumFixture(cookie: string, album: TestEvent) {
  const response = await authedFetch(`/api/events/${album.id}`, cookie, { method: "DELETE" });
  expect(response.status).toBe(200);
  albumSQL(
    album,
    `DELETE FROM pixshar_album_activation WHERE purchase_id IN (SELECT id FROM pixshar_album_purchase WHERE deleted_album_prefix='${album.id}/');
     DELETE FROM pixshar_album_purchase WHERE deleted_album_prefix='${album.id}/';
     DELETE FROM pixshar_object_cleanup WHERE key='${album.id}/' AND prefix`,
  );
}

describe("Approved album offers", () => {
  it("publishes the four versioned, gross EUR offers", async () => {
    const response = await fetch(`${API}/api/album-offers`);
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual([
      {
        id: "5gb-90d",
        version: 1,
        currency: "EUR",
        grossCents: 2400,
        originalBytes: 5000000000,
        termDays: 90,
      },
      {
        id: "5gb-365d",
        version: 1,
        currency: "EUR",
        grossCents: 3900,
        originalBytes: 5000000000,
        termDays: 365,
      },
      {
        id: "25gb-90d",
        version: 1,
        currency: "EUR",
        grossCents: 4400,
        originalBytes: 25000000000,
        termDays: 90,
      },
      {
        id: "25gb-365d",
        version: 1,
        currency: "EUR",
        grossCents: 7900,
        originalBytes: 25000000000,
        termDays: 365,
      },
    ]);
  });
});

describe.skipIf(
  process.env.PIXSHAR_HOSTED_MODE !== "true" || process.env.PIXSHAR_PAID_ALBUMS_ENABLED !== "true",
)("Approved hosted album purchase", () => {
  let cookie: string;
  let album: TestEvent;

  beforeAll(async () => {
    cookie = await signInAdmin();
    album = await createEvent(cookie, { name: "Wedding album" });
  });

  afterAll(async () => {
    if (album) await removeAlbumFixture(cookie, album);
  });

  it("snapshots server terms without activating and handles retries", async () => {
    const path = `/api/events/${album.id}/purchase`;
    const request = () =>
      authedFetch(path, cookie, {
        method: "POST",
        body: JSON.stringify({
          offerId: "5gb-90d",
          version: 1,
          grossCents: 1,
          originalBytes: 99999999999,
        }),
      });
    expect((await fetch(`${API}${path}`, { method: "POST" })).status).toBe(401);
    const created = await request();
    expect(created.status).toBe(201);
    const { id } = (await created.json()) as { id: string };
    if (process.env.PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED !== "true") {
      const disabled = await authedFetch(`/api/admin/album-purchases/${id}/verify-paid`, cookie, {
        method: "POST",
        body: JSON.stringify({ verified: true, reference: `bank-${id}` }),
      });
      expect(disabled.status).toBe(404);
    }
    const retried = await request();
    expect(retried.status).toBe(201);
    expect(await retried.json()).toEqual({ id });
    const inventoryPath = `/api/admin/album-purchases/${id}/inventory`;
    expect((await fetch(`${API}${inventoryPath}`)).status).toBe(401);
    const inventory = await authedFetch(inventoryPath, cookie);
    expect(inventory.status).toBe(200);
    expect(await inventory.json()).toEqual({
      checkedAt: null,
      originalBytes: 0,
      objectVersionBytes: 0,
      multipartBytes: 0,
      driftCount: 0,
      uploadBlocked: false,
    });
    const entitlement = await authedFetch(`/api/events/${album.id}/entitlement`, cookie);
    expect(entitlement.status).toBe(200);
    expect(await entitlement.json()).toEqual({
      id,
      offerId: "5gb-90d",
      version: 1,
      currency: "EUR",
      grossCents: 2400,
      originalBytes: 5000000000,
      usedOriginalBytes: 0,
      uploadBlocked: false,
      paymentHold: false,
      termDays: 90,
      paidAt: null,
      expiresAt: null,
    });
    const photo = readFileSync("pixshar-go/pixshar/testdata/bell-100px.heic");
    const upload = await authedFetch(`/api/upload/events/${album.id}/photos/init`, cookie, {
      method: "POST",
      body: JSON.stringify({
        files: [
          {
            fileName: "bell-100px.heic",
            ext: "heic",
            contentType: "image/heic",
            size: photo.length,
            fileHash: createHash("sha256").update(photo).digest("hex"),
          },
        ],
      }),
    });
    expect(upload.status).toBe(403);
    const conflict = await authedFetch(path, cookie, {
      method: "POST",
      body: JSON.stringify({ offerId: "25gb-365d", version: 1 }),
    });
    expect(conflict.status).toBe(409);
  });

  it("returns clean denial at the signed-grant expiry boundary", async () => {
    const target = await createEvent(cookie, { name: "Expiry boundary wedding" });
    const photoId = `boundary-${target.id}`;
    const key = `${target.id}/${photoId}/original.jpg`;
    try {
      const created = await authedFetch(`/api/events/${target.id}/purchase`, cookie, {
        method: "POST",
        body: JSON.stringify({ offerId: "5gb-90d", version: 1 }),
      });
      expect(created.status).toBe(201);
      // The schema counts a term in 24-hour days; interval '90 days' would follow the database's clock changes.
      albumSQL(
        target,
        `UPDATE pixshar_album_purchase
        SET paid_at=now()-interval '24 hours',expires_at=now()-interval '24 hours'+term_days*interval '24 hours'
        WHERE event_id='${target.id}'; INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,"updatedAt")
        VALUES('${photoId}','${target.id}','${key}','${key}','${key}','PROCESSED',now())`,
      );
      const image = readFileSync("tests/fixtures/media/parity.jpg");
      await testS3.send(
        new PutObjectCommand({
          Bucket: S3_BUCKET,
          Key: key,
          Body: image,
          ContentType: "image/jpeg",
        }),
      );
      const guestCookie = await unlockGallery(target.slug, "gallery-pass");
      albumSQL(
        target,
        `WITH t AS (SELECT clock_timestamp()+interval '1 second' AS expiry)
        UPDATE pixshar_album_purchase SET paid_at=t.expiry-term_days*interval '24 hours',expires_at=t.expiry FROM t WHERE event_id='${target.id}'`,
      );
      const detail = await authedFetch(`/api/events/${target.id}`, cookie);
      expect(detail.status).toBe(200);
      const value = (await detail.json()) as {
        accessState: string;
        photos: unknown[];
        password?: string;
      };
      expect(value.accessState).toBe("expired");
      expect(value.photos).toEqual([]);
      expect(value.password).toBeUndefined();
      const download = await authedFetch(
        `/api/events/${target.id}/photos/${photoId}/download`,
        cookie,
      );
      expect(download.status).toBe(403);
      const guest = await fetch(`${API}/api/gallery/${target.slug}`, {
        headers: { Cookie: guestCookie },
      });
      expect([401, 403]).toContain(guest.status);
    } finally {
      await removeAlbumFixture(cookie, target);
    }
  });

  it.skipIf(process.env.PIXSHAR_MANUAL_ALBUM_ACTIVATION_ENABLED !== "true")(
    "starts one fixed term only after a trusted administrator attests verified payment",
    async () => {
      const target = await createEvent(cookie, { name: "Verified wedding album" });
      try {
        const created = await authedFetch(`/api/events/${target.id}/purchase`, cookie, {
          method: "POST",
          body: JSON.stringify({ offerId: "5gb-90d", version: 1 }),
        });
        expect(created.status).toBe(201);
        const { id: purchaseId } = (await created.json()) as { id: string };
        const path = `/api/admin/album-purchases/${purchaseId}/verify-paid`;
        const reference = `bank-${purchaseId}`;
        const attest = (verified: boolean, value: string) =>
          authedFetch(path, cookie, {
            method: "POST",
            body: JSON.stringify({ verified, reference: value }),
          });
        expect((await fetch(`${API}${path}`, { method: "POST" })).status).toBe(401);
        expect((await attest(false, reference)).status).toBe(400);
        expect((await attest(true, "x")).status).toBe(400);
        const activated = await attest(true, reference);
        expect(activated.status).toBe(200);
        const result = (await activated.json()) as { paidAt: string };
        const retried = await attest(true, reference);
        expect(retried.status).toBe(200);
        expect(await retried.json()).toEqual(result);
        expect((await attest(true, `${reference}-different`)).status).toBe(409);
        const entitlementResponse = await authedFetch(
          `/api/events/${target.id}/entitlement`,
          cookie,
        );
        expect(entitlementResponse.status).toBe(200);
        const entitlement = (await entitlementResponse.json()) as {
          paidAt: string;
          expiresAt: string;
        };
        expect(Date.parse(entitlement.paidAt)).toBe(Date.parse(result.paidAt));
        expect(Date.parse(entitlement.expiresAt) - Date.parse(entitlement.paidAt)).toBe(
          90 * 24 * 60 * 60 * 1000,
        );
        const other = await createEvent(cookie, { name: "Another wedding album" });
        try {
          const secondPurchase = await authedFetch(`/api/events/${other.id}/purchase`, cookie, {
            method: "POST",
            body: JSON.stringify({ offerId: "5gb-90d", version: 1 }),
          });
          expect(secondPurchase.status).toBe(201);
          const { id } = (await secondPurchase.json()) as { id: string };
          const duplicate = await authedFetch(
            `/api/admin/album-purchases/${id}/verify-paid`,
            cookie,
            {
              method: "POST",
              body: JSON.stringify({ verified: true, reference }),
            },
          );
          expect(duplicate.status).toBe(409);
        } finally {
          await removeAlbumFixture(cookie, other);
        }
      } finally {
        await removeAlbumFixture(cookie, target);
      }
    },
  );
});
