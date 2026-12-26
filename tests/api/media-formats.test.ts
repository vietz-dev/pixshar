import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { execFileSync } from "node:child_process";
import { mkdtemp, rm, writeFile } from "node:fs/promises";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterAll, beforeAll, expect, it } from "vitest";
import {
  API,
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

it("retains JPEG, PNG, WebP and HEIF original bytes and legacy .jpg attachment names", async () => {
  const started = performance.now();
  const phase = (name: string) =>
    console.log(`Media format phase: ${name} at ${Math.round(performance.now() - started)} ms`);
  phase("upload started");
  const sources = await Promise.all(
    [
      ["jpg", "jpeg"],
      ["png", "png"],
      ["webp", "webp"],
      ["heic", "heic"],
      ["heic", "heif"],
    ].map(async ([extension, subtype], index) => {
      const bytes = await readFile(
        new URL(`../fixtures/media/parity.${extension}`, import.meta.url),
      );
      // The alternate HEIF MIME exercises a distinct upload of the same encoded image.
      const content =
        index === 4 ? Buffer.concat([bytes, Buffer.from([0, 0, 0, 8, 102, 114, 101, 101])]) : bytes;
      const fileHash = createHash("sha256").update(content).digest("hex");
      return {
        fileName: `original.${subtype}`,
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
      files: sources.map(({ content: _content, ...meta }) => meta),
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
      expect(download.headers.get("content-disposition")).toMatch(/attachment; filename=".*\.jpg"/);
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
    await Promise.all(
      Object.entries(variants).flatMap(([quality, variant]) =>
        variant.parts.map(async (part, index) => {
          const response = await fetch(part.url);
          expect(response.status).toBe(200);
          expect(response.headers.get("content-disposition")).toMatch(
            /attachment; filename=".*\.zip"/,
          );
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
          expect(Object.keys(result)).toHaveLength(part.photoCount);
          for (const [member, [magic, digest]] of Object.entries(result)) {
            const match = member.match(
              new RegExp(`^${event.slug}/color_sample/([a-f0-9]+)\\.jpg$`),
            );
            expect(match).not.toBeNull();
            if (quality === "ORIGINAL") expect(digest).toBe(sourceById.get(match![1])!.fileHash);
            else expect(magic).toMatch(/^ffd8ff/);
          }
        }),
      ),
    );
    phase("archive download completed");
  } finally {
    await rm(directory, { recursive: true, force: true });
  }
});
