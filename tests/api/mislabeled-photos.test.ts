import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { fileURLToPath } from "node:url";
import { beforeAll, expect, it } from "vitest";
import {
  attachmentName,
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadSigned,
} from "./helpers.js";

let ownerCookie: string;
beforeAll(async () => {
  ownerCookie = await signInAdmin();
});

it.each([
  {
    actor: "guest",
    format: "png",
    ext: "jpg",
    declaredType: "image/jpeg",
    actualType: "image/png",
  },
  {
    actor: "owner",
    format: "webp",
    ext: "jpg",
    declaredType: "image/jpeg",
    actualType: "image/webp",
  },
  {
    actor: "owner",
    format: "png",
    ext: "heif",
    declaredType: "image/heif",
    actualType: "image/png",
  },
])(
  "finishes a $format photo uploaded by a $actor as .$ext",
  async ({ actor, format, ext, declaredType, actualType }) => {
    const source = fileURLToPath(
      new URL("../../pixshar-go/pixshar/testdata/bell-100px.heic", import.meta.url),
    );
    const bytes = execFileSync(process.env.PIXSHAR_TEST_MAGICK ?? "convert", [
      source,
      "-strip",
      `${format}:-`,
    ]);
    const password = "format-fixture";
    const event = await createEvent(ownerCookie, { password });
    try {
      const galleryCookie = await unlockGallery(event.slug, password);
      const gallery = `/api/gallery/${event.slug}`;
      const ownerUpload = `/api/upload/events/${event.id}/photos`;
      const upload = actor === "guest" ? `${gallery}/upload` : ownerUpload;
      const cookie = actor === "guest" ? galleryCookie : ownerCookie;
      const init = await authedFetch(`${upload}/init`, cookie, {
        method: "POST",
        body: JSON.stringify({
          files: [
            {
              fileName: `screenshot.${ext}`,
              ext,
              contentType: declaredType,
              size: bytes.length,
              fileHash: createHash("sha256").update(bytes).digest("hex"),
            },
          ],
        }),
      });
      expect(init.status).toBe(200);
      const {
        photos: [{ id, uploadUrl, uploadToken }],
      } = (await init.json()) as {
        photos: { id: string; uploadUrl: string; uploadToken?: string }[];
      };
      await uploadSigned(uploadUrl, bytes, declaredType);
      const complete = await authedFetch(`${upload}/complete`, cookie, {
        method: "POST",
        body: JSON.stringify({ photoIds: [id], uploadTokens: { [id]: uploadToken } }),
      });
      expect(complete.status).toBe(202);
      await expect
        .poll(
          async () => {
            const status = await authedFetch(`${ownerUpload}/status`, ownerCookie);
            return await status.json();
          },
          { timeout: 20_000, interval: 1_000 },
        )
        .toMatchObject({ pending: 0, processed: 1, failed: 0 });

      const original = await authedFetch(`${gallery}/photos/${id}/download`, galleryCookie);
      expect(original.status).toBe(200);
      const { url } = (await original.json()) as { url: string };
      const download = await fetch(url);
      expect(download.status).toBe(200);
      expect(download.headers.get("content-type")).toBe(actualType);
      expect(attachmentName(download)).toBe(`screenshot.${format}`);
      expect(Buffer.from(await download.arrayBuffer())).toEqual(bytes);
    } finally {
      await deleteEvent(ownerCookie, event.id);
    }
  },
  60_000,
);
