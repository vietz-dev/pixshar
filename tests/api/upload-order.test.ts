import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { expect, it } from "vitest";
import {
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadSigned,
  waitUntilProcessed,
} from "./helpers.js";

// Source: a reported fault, photos picked as 1 to 12 showed as 4 3 7 11 9 5 2 6 12 1 8 10.
it("shows the photos of one upload in the order picked, newest upload first", async () => {
  const owner = await signInAdmin();
  const event = await createEvent(owner, { password: "picked-order" });
  try {
    const jpeg = await readFile(new URL("../fixtures/media/parity.jpg", import.meta.url));
    const prefix = `/api/upload/events/${event.id}/photos`;
    const labels = new Map<string, string>();
    const send = async (names: string[], uploadId?: string) => {
      const files = names.map((name) => {
        const bytes = Buffer.concat([jpeg, Buffer.from(name)]);
        return { name, bytes, fileHash: createHash("sha256").update(bytes).digest("hex") };
      });
      const init = await authedFetch(`${prefix}/init`, owner, {
        method: "POST",
        body: JSON.stringify({
          uploadId,
          files: files.map(({ name, bytes, fileHash }) => ({
            fileName: `${name}.jpg`,
            ext: "jpg",
            contentType: "image/jpeg",
            size: bytes.length,
            fileHash,
          })),
        }),
      });
      expect(init.status).toBe(200);
      const { photos } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
      await Promise.all(
        photos.map(({ id, uploadUrl }, index) => {
          labels.set(id, files[index].name);
          return uploadSigned(uploadUrl, files[index].bytes, "image/jpeg");
        }),
      );
      const complete = await authedFetch(`${prefix}/complete`, owner, {
        method: "POST",
        body: JSON.stringify({ photoIds: photos.map(({ id }) => id) }),
      });
      expect(complete.status).toBe(202);
    };
    const shown = async (path: string, cookie: string) => {
      const response = await authedFetch(path, cookie);
      expect(response.status).toBe(200);
      const { photos } = (await response.json()) as { photos: { id: string }[] };
      return photos.map(({ id }) => labels.get(id));
    };

    // The browser sends at most 200 files per request, so one upload can span several.
    await send(["a1", "a2", "a3", "a4", "a5", "a6"], "upload-a");
    await send(["b1", "b2", "b3"]);
    await send(["a7", "a8", "a9", "a10", "a11", "a12"], "upload-a");
    const order = "b1 b2 b3 a1 a2 a3 a4 a5 a6 a7 a8 a9 a10 a11 a12";
    expect((await shown(`/api/events/${event.id}`, owner)).join(" ")).toBe(order);

    await waitUntilProcessed(owner, event.id);
    const guest = await unlockGallery(event.slug, "picked-order");
    expect((await shown(`/api/gallery/${event.slug}`, guest)).join(" ")).toBe(order);
  } finally {
    await deleteEvent(owner, event.id);
  }
}, 90_000);
