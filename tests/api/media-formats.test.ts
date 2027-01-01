import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { execFileSync } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, expect, it } from "vitest";
import {
  API,
  attachmentName,
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadSigned,
} from "./helpers.js";

let cookie: string;
let event: Awaited<ReturnType<typeof createEvent>>;
beforeAll(async () => {
  cookie = await signInAdmin();
  event = await createEvent(cookie, { password: "format-fixture" });
});
afterAll(async () => {
  if (event) await deleteEvent(cookie, event.id);
});

// Source: originals must download with their real extension and a readable name, singly and in the ZIP.
it("downloads JPEG, PNG, WebP and HEIF originals unchanged under their own names", async () => {
  const started = performance.now();
  const phase = (name: string) =>
    console.log(`Media format phase: ${name} at ${Math.round(performance.now() - started)} ms`);
  phase("upload started");
  const sources = await Promise.all(
    [
      ["jpg", "jpeg", "IMG_4821.JPG", "IMG_4821.jpg"],
      ["png", "png", "Screenshot 24.12.2026.png", "Screenshot 24.12.2026.png"],
      ["webp", "webp", "Müller & Jäger.webp", "Müller & Jäger.webp"],
      ["heic", "heic", "IMG_4821.HEIC", "IMG_4821 (2).heic"],
      ["heic", "heif", "img_4821.heif", "img_4821 (3).heif"],
    ].map(async ([extension, subtype, fileName, savedAs], index) => {
      const bytes = await readFile(
        new URL(`../fixtures/media/parity.${extension}`, import.meta.url),
      );
      // The alternate HEIF MIME exercises a distinct upload of the same encoded image.
      const content =
        index === 4 ? Buffer.concat([bytes, Buffer.from([0, 0, 0, 8, 102, 114, 101, 101])]) : bytes;
      const fileHash = createHash("sha256").update(content).digest("hex");
      return {
        fileName,
        savedAs,
        ext: subtype,
        contentType: `image/${subtype}`,
        size: content.length,
        fileHash,
        content,
      };
    }),
  );
  const prefix = `/api/upload/events/${event.id}/photos`;
  const init = await authedFetch(`${prefix}/init`, cookie, {
    method: "POST",
    body: JSON.stringify({
      files: sources.map(({ content: _content, savedAs: _savedAs, ...meta }) => meta),
      photographerName: "Color sample",
    }),
  });
  expect(init.status).toBe(200);
  const { photos } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
  await Promise.all(
    photos.map((photo, index) =>
      uploadSigned(photo.uploadUrl, sources[index].content, sources[index].contentType),
    ),
  );
  const confirm = await authedFetch(`${prefix}/complete`, cookie, {
    method: "POST",
    body: JSON.stringify({ photoIds: photos.map(({ id }) => id) }),
  });
  expect(confirm.status).toBe(202);
  phase("processing started");
  await expect
    .poll(
      async () => {
        const r = await authedFetch(`${prefix}/status`, cookie);
        return await r.json();
      },
      { timeout: 30_000, interval: 1_000 },
    )
    .toMatchObject({ pending: 0, processed: sources.length, failed: 0 });

  phase("download started");
  const galleryCookie = await unlockGallery(event.slug, "format-fixture");
  const sourceById = new Map(photos.map(({ id }, index) => [id, sources[index]]));
  await Promise.all(
    photos.map(async ({ id }) => {
      const r = await fetch(`${API}/api/gallery/${event.slug}/photos/${id}/download`, {
        headers: { Cookie: galleryCookie },
      });
      expect(r.status).toBe(200);
      const { url } = (await r.json()) as { url: string };
      const download = await fetch(url);
      expect(download.status).toBe(200);
      expect(attachmentName(download)).toBe(sourceById.get(id)!.savedAs);
      expect(download.headers.get("content-type")).toBe(sourceById.get(id)!.contentType);
      expect(Buffer.from(await download.arrayBuffer())).toEqual(sourceById.get(id)!.content);
      expect((await fetch(new URL(new URL(url).pathname, url))).status).toBe(403);
    }),
  );

  phase("archive started");
  const directory = await mkdtemp(join(tmpdir(), "pixshar-zip-"));
  try {
    async function archives() {
      const r = await fetch(`${API}/api/gallery/${event.slug}/download`, {
        headers: { Cookie: galleryCookie },
      });
      expect(r.status).toBe(200);
      return (await r.json()).variants as Record<
        string,
        { parts: { photoCount: number; url: string }[] }
      >;
    }
    await expect
      .poll(
        async () =>
          Object.values(await archives()).map((variant) => {
            return variant.parts.reduce((count, part) => count + part.photoCount, 0);
          }),
        { timeout: 15_000, interval: 600 },
      )
      .toEqual([5, 5]);
    phase("archive download started");
    const variants = await archives();
    const unpacked: Record<string, Map<string, string>> = {
      ORIGINAL: new Map(),
      DISPLAY: new Map(),
    };
    await Promise.all(
      Object.entries(variants).flatMap(([quality, variant]) =>
        variant.parts.map(async (part, index) => {
          const response = await fetch(part.url);
          expect(response.status).toBe(200);
          expect(attachmentName(response)).toMatch(/\.zip$/);
          const path = join(directory, `${quality}-${index}.zip`);
          await writeFile(path, Buffer.from(await response.arrayBuffer()));
          const result = JSON.parse(
            execFileSync(
              "python3",
              [
                "-c",
                `
import hashlib, json, sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as archive:
    assert archive.testzip() is None
    print(json.dumps({entry: [archive.read(entry)[:4].hex(), hashlib.sha256(archive.read(entry)).hexdigest()]
        for entry in archive.namelist()}))
`,
                path,
              ],
              { encoding: "utf8" },
            ),
          ) as Record<string, [string, string]>;
          for (const [member, [magic, digest]] of Object.entries(result)) {
            unpacked[quality].set(member, quality === "ORIGINAL" ? digest : magic.slice(0, 6));
          }
        }),
      ),
    );
    const folder = `${event.slug}/color_sample/`;
    expect(unpacked.ORIGINAL).toEqual(
      new Map(sources.map(({ savedAs, fileHash }) => [folder + savedAs, fileHash])),
    );
    expect(unpacked.DISPLAY).toEqual(
      new Map(sources.map(({ savedAs }) => [folder + savedAs.replace(/\w+$/, "jpg"), "ffd8ff"])),
    );
    phase("archive download completed");
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});
