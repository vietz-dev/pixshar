import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { expect, it } from "vitest";
import {
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadAndProcessPhoto,
  uploadSigned,
} from "./helpers.js";

// Stated intent: unsent photos are nobody's notice, and the owner can remove failed ones.
it("removes only failed photos and never reports an unsent one", async () => {
  const cookie = await signInAdmin();
  const password = "gallery-pass-123";
  const event = await createEvent(cookie, { password });
  const uploads = `/api/upload/events/${event.id}/photos`;
  const reserve = async (bytes: Buffer) => {
    const response = await authedFetch(`${uploads}/init`, cookie, {
      method: "POST",
      body: JSON.stringify({
        files: [
          {
            fileName: "IMG_0042.jpg",
            ext: "jpg",
            contentType: "image/jpeg",
            size: bytes.length,
            fileHash: createHash("sha256").update(bytes).digest("hex"),
          },
        ],
      }),
    });
    expect(response.status).toBe(200);
    const { photos } = (await response.json()) as {
      photos: { id: string; uploadUrl: string }[];
    };
    return photos[0];
  };
  const send = async (photo: { id: string; uploadUrl: string }, bytes: Buffer) => {
    await uploadSigned(photo.uploadUrl, bytes, "image/jpeg");
    const complete = await authedFetch(`${uploads}/complete`, cookie, {
      method: "POST",
      body: JSON.stringify({ photoIds: [photo.id] }),
    });
    expect(complete.status).toBe(202);
  };
  try {
    const galleryCookie = await unlockGallery(event.slug, password);
    const guestCounts = async () => {
      const response = await authedFetch(`/api/gallery/${event.slug}`, galleryCookie);
      return ((await response.json()) as { photoCounts: object }).photoCounts;
    };
    const ownerPhotos = async () => {
      const response = await authedFetch(`/api/events/${event.id}`, cookie);
      return ((await response.json()) as { photos: { id: string }[] }).photos.map(({ id }) => id);
    };
    const listedPhotos = async () => {
      const response = await authedFetch("/api/events", cookie);
      const events = (await response.json()) as {
        id: string;
        _count: { photos: number };
      }[];
      return events.find(({ id }) => id === event.id)?._count.photos;
    };
    const jpeg = await readFile("tests/fixtures/media/parity.jpg");

    const processed = await uploadAndProcessPhoto(cookie, event);
    const unsent = await reserve(jpeg);
    expect(await guestCounts()).toEqual({
      total: 1,
      pending: 0,
      processed: 1,
      failed: 0,
    });
    expect(await ownerPhotos()).toEqual([processed]);
    expect(await listedPhotos()).toBe(1);

    const truncated = jpeg.subarray(0, jpeg.length / 2);
    const broken = await reserve(truncated);
    await send(broken, truncated);
    await expect
      .poll(guestCounts, { timeout: 20_000, interval: 500 })
      .toEqual({ total: 2, pending: 0, processed: 1, failed: 1 });

    const removal = await authedFetch(`/api/events/${event.id}/photos/failed`, cookie, {
      method: "DELETE",
    });
    expect(removal.status).toBe(200);
    expect(await removal.json()).toEqual({ success: true, deleted: 1 });
    expect(await guestCounts()).toEqual({
      total: 1,
      pending: 0,
      processed: 1,
      failed: 0,
    });
    expect(await ownerPhotos()).toEqual([processed]);

    await send(unsent, jpeg);
    await expect
      .poll(guestCounts, { timeout: 20_000, interval: 500 })
      .toEqual({ total: 2, pending: 0, processed: 2, failed: 0 });
  } finally {
    await deleteEvent(cookie, event.id);
  }
}, 120_000);
