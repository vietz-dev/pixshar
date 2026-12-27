import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { describe, expect, it } from "vitest";
import {
  API,
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadSigned,
} from "./helpers.js";

type Archive = { variants: Record<string, { parts: { url: string; photoCount: number }[] }> };

describe("Approved Fly readiness: immediate archive deletion privacy", () => {
  it("revokes current and previously issued archive links when a photo is deleted", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { password: "archive-password" });
    try {
      const bytes = await readFile(new URL("../fixtures/media/parity.jpg", import.meta.url));
      const init = await authedFetch(`/api/upload/events/${event.id}/photos/init`, admin, {
        method: "POST",
        body: JSON.stringify({
          files: [
            {
              fileName: "event-photo.jpg",
              ext: "jpg",
              contentType: "image/jpeg",
              size: bytes.length,
              fileHash: createHash("sha256").update(bytes).digest("hex"),
            },
          ],
        }),
      });
      expect(init.status).toBe(200);
      const { photos } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
      await uploadSigned(photos[0].uploadUrl, bytes, "image/jpeg");
      const complete = await authedFetch(`/api/upload/events/${event.id}/photos/complete`, admin, {
        method: "POST",
        body: JSON.stringify({ photoIds: [photos[0].id] }),
      });
      expect(complete.status).toBe(202);
      await expect
        .poll(
          async () => {
            const response = await authedFetch(
              `/api/upload/events/${event.id}/photos/status`,
              admin,
            );
            return response.json();
          },
          { timeout: 30_000, interval: 1_000 },
        )
        .toMatchObject({ pending: 0, processed: 1, failed: 0 });

      const guest = await unlockGallery(event.slug, "archive-password");
      const archives = async (): Promise<Archive> => {
        const response = await fetch(`${API}/api/gallery/${event.slug}/download`, {
          headers: { Cookie: guest },
        });
        expect(response.status).toBe(200);
        return response.json() as Promise<Archive>;
      };
      await expect
        .poll(async () => (await archives()).variants.ORIGINAL.parts.length, {
          timeout: 20_000,
          interval: 1_000,
        })
        .toBe(1);
      const first = (await archives()).variants.ORIGINAL.parts[0].url;
      expect((await fetch(first)).status).toBe(200);
      const rebuild = await authedFetch(`/api/events/${event.id}/download/rebuild-all`, admin, {
        method: "POST",
      });
      expect(rebuild.status).toBe(200);
      await expect
        .poll(
          async () => {
            const part = (await archives()).variants.ORIGINAL.parts[0];
            return part !== undefined && new URL(part.url).pathname !== new URL(first).pathname;
          },
          { timeout: 20_000, interval: 1_000 },
        )
        .toBe(true);
      const current = (await archives()).variants.ORIGINAL.parts[0].url;
      expect((await fetch(current)).status).toBe(200);

      const deleted = await authedFetch(`/api/events/${event.id}/photos/${photos[0].id}`, admin, {
        method: "DELETE",
      });
      expect(deleted.status).toBe(200);
      expect((await fetch(first)).status).toBe(404);
      expect((await fetch(current)).status).toBe(404);
      const after = await archives();
      expect(after.variants.ORIGINAL.parts).toHaveLength(0);
      expect(after.variants.DISPLAY.parts).toHaveLength(0);
    } finally {
      await deleteEvent(admin, event.id);
    }
  }, 90_000);
});
