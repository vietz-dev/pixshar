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
} from "./helpers.js";

const qualities = ["ORIGINAL", "DISPLAY"] as const;
type Variants = Record<
  (typeof qualities)[number],
  { status: string; building: boolean; parts: { url: string }[] }
>;

it("rebuilds Original and Display ZIPs when the owner changes or clears a photographer", async () => {
  const owner = await signInAdmin();
  const event = await createEvent(owner, { password: "archive-photographer" });
  try {
    const guest = await unlockGallery(event.slug, "archive-photographer");
    const archives = async (): Promise<Variants> => {
      const response = await authedFetch(
        `/api/gallery/${event.slug}/download?quality=original`,
        guest,
      );
      expect(response.status).toBe(200);
      const { variants } = (await response.json()) as { variants: Variants };
      return variants;
    };
    const bytes = await readFile(new URL("../fixtures/media/parity.jpg", import.meta.url));
    const init = await authedFetch(`/api/upload/events/${event.id}/photos/init`, owner, {
      method: "POST",
      body: JSON.stringify({
        photographerName: "Wrong Name",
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
    const {
      photos: [{ id: photoId, uploadUrl }],
    } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
    await uploadSigned(uploadUrl, bytes, "image/jpeg");
    const complete = await authedFetch(`/api/upload/events/${event.id}/photos/complete`, owner, {
      method: "POST",
      body: JSON.stringify({ photoIds: [photoId] }),
    });
    expect(complete.status).toBe(202);

    const waitForFolder = async (folder: string) => {
      await expect
        .poll(
          async () => {
            const variants = await archives();
            return Promise.all(
              qualities.map(async (quality) => {
                const { status, building, parts } = variants[quality];
                if (building || parts.length !== 1) return [`${status}, ${parts.length} parts`];
                const response = await fetch(parts[0].url);
                expect(response.status).toBe(200);
                const zip = Buffer.from(await response.arrayBuffer());
                return ["wrong_name", "right_name", "unknown"].filter((name) =>
                  zip.includes(`${event.slug}/${name}/event-photo.jpg`),
                );
              }),
            );
          },
          { timeout: 30_000, interval: 2_500 },
        )
        .toEqual([[folder], [folder]]);
    };
    const setCredit = async (photographerName: string) => {
      const response = await authedFetch(`/api/events/${event.id}/photos`, owner, {
        method: "PATCH",
        body: JSON.stringify({ photoIds: [photoId], photographerName }),
      });
      expect(response.status).toBe(200);
    };
    const partKeys = (variants: Variants) =>
      qualities.map((quality) => variants[quality].parts.map(({ url }) => new URL(url).pathname));

    await waitForFolder("wrong_name");
    await setCredit("Right Name");
    await waitForFolder("right_name");
    await setCredit("");
    await waitForFolder("unknown");
    const cleared = partKeys(await archives());

    await setCredit("  ");
    const unchanged = await archives();
    expect(qualities.map((quality) => unchanged[quality].building)).toEqual([false, false]);
    expect(partKeys(unchanged)).toEqual(cleared);
  } finally {
    await deleteEvent(owner, event.id);
  }
}, 90_000);
