import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test, type Page } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const samples = [
  {
    file: "exif-6.jpg",
    compactName: "exif-6.jpg",
    mime: "image/jpeg",
    width: 1,
    height: 2,
    colors: ["blue", "red", "yellow", "green"],
  },
  {
    file: "exif-2.jpg",
    compactName: "exif-2.jpg",
    mime: "image/jpeg",
    width: 2,
    height: 1,
    colors: ["green", "red", "yellow", "blue"],
  },
  {
    file: "exif-6.heic",
    compactName: "exif-6 (2).jpg",
    mime: "image/heic",
    width: 1,
    height: 2,
    colors: ["blue", "red", "yellow", "green"],
  },
];

function digest(body: Buffer) {
  return createHash("sha256").update(body).digest("hex");
}

async function observe(page: Page, jpeg: Buffer) {
  expect(jpeg.subarray(0, 3).toString("hex")).toBe("ffd8ff");
  return page.evaluate(async (source) => {
    const image = new Image();
    image.src = `data:image/jpeg;base64,${source}`;
    await image.decode();
    const canvas = document.createElement("canvas");
    canvas.width = image.naturalWidth;
    canvas.height = image.naturalHeight;
    const context = canvas.getContext("2d")!;
    context.drawImage(image, 0, 0);
    const colors = [
      [0.25, 0.25],
      [0.75, 0.25],
      [0.25, 0.75],
      [0.75, 0.75],
    ].map(([x, y]) => {
      const [r, g, b] = context.getImageData(
        Math.floor(x * canvas.width),
        Math.floor(y * canvas.height),
        1,
        1,
      ).data;
      if (r > 140 && g > 140 && b < 90) return "yellow";
      if (r > g * 1.5 && r > b * 1.5) return "red";
      if (g > r * 1.5 && g > b * 1.5) return "green";
      if (b > r * 1.5 && b > g * 1.5) return "blue";
      return `unclassified ${r},${g},${b}`;
    });
    return { width: canvas.width, height: canvas.height, colors };
  }, jpeg.toString("base64"));
}

test("applies Exif rotation and reflection to display, thumbnail and compact ZIP while retaining originals", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const admin = await apiSignIn();
  const event = await apiCreateEvent(admin, {
    name: "Orientation Fixture",
    slug: uniqueSlug("orientation"),
    password: "orientation-fixture",
  });
  try {
    const files = await Promise.all(
      samples.map(async (sample) => ({
        ...sample,
        bytes: await readFile(join(process.cwd(), "tests", "fixtures", "media", sample.file)),
      })),
    );
    const photoPath = `${API}/api/upload/events/${event.id}/photos`;
    const init = await fetch(photoPath + "/init", {
      method: "POST",
      headers: { Cookie: admin, "Content-Type": "application/json" },
      body: JSON.stringify({
        files: files.map(({ file, mime, bytes }) => ({
          fileName: file,
          ext: file.split(".").at(-1),
          contentType: mime,
          size: bytes.length,
          fileHash: digest(bytes),
        })),
      }),
    });
    expect(init.status).toBe(200);
    const { photos } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
    expect(photos).toHaveLength(files.length);
    await Promise.all(
      photos.map(async ({ uploadUrl }, index) => {
        const result = await fetch(uploadUrl, {
          method: "PUT",
          headers: { "Content-Type": files[index].mime },
          body: files[index].bytes,
        });
        expect(result.status).toBe(200);
      }),
    );
    const completed = await fetch(photoPath + "/complete", {
      method: "POST",
      headers: { Cookie: admin, "Content-Type": "application/json" },
      body: JSON.stringify({ photoIds: photos.map(({ id }) => id) }),
    });
    expect(completed.status).toBe(202);
    await expect
      .poll(
        async () => {
          const result = await fetch(photoPath + "/status", { headers: { Cookie: admin } });
          return (await result.json()).processed;
        },
        { timeout: 20_000 },
      )
      .toBe(files.length);

    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${event.slug}`);
    await page.locator("input[type=password]").fill("orientation-fixture");
    await page.getByRole("button", { name: /unlock/i }).click();
    await expect(page).toHaveURL(/\/view$/);
    const root = `${API}/api/gallery/${event.slug}`;
    const gallery = await page.request.get(root);
    expect(gallery.status()).toBe(200);
    const { photos: displayed } = (await gallery.json()) as {
      photos: { id: string; displayUrl: string; thumbUrl: string }[];
    };
    expect(displayed).toHaveLength(files.length);

    const archiveParts = async () => {
      const result = await page.request.get(root + "/download");
      expect(result.status()).toBe(200);
      return (await result.json()).variants.DISPLAY.parts as { url: string; photoCount: number }[];
    };
    await expect
      .poll(async () => (await archiveParts()).reduce((sum, part) => sum + part.photoCount, 0), {
        timeout: 20_000,
      })
      .toBe(files.length);
    const entries = new Map<string, Buffer>();
    for (const part of await archiveParts()) {
      const response = await page.request.get(part.url);
      expect(response.status()).toBe(200);
      const records = JSON.parse(
        execFileSync(
          "python3",
          [
            "-c",
            `
import base64, io, json, pathlib, sys, zipfile
with zipfile.ZipFile(io.BytesIO(sys.stdin.buffer.read())) as archive:
    assert archive.testzip() is None
    print(json.dumps({pathlib.PurePosixPath(n).name: base64.b64encode(archive.read(n)).decode() for n in archive.namelist()}))
`,
          ],
          { input: await response.body(), encoding: "utf8", maxBuffer: 8 * 1024 * 1024 },
        ),
      ) as Record<string, string>;
      for (const [name, encoded] of Object.entries(records))
        entries.set(name, Buffer.from(encoded, "base64"));
    }
    expect(entries.size).toBe(files.length);

    for (const [index, photo] of photos.entries()) {
      const fixture = files[index];
      const variants = displayed.find(({ id }) => id === photo.id)!;
      expect(variants).toBeDefined();
      const display = await page.request.get(variants.displayUrl);
      const thumb = await page.request.get(variants.thumbUrl);
      expect(display.status()).toBe(200);
      expect(thumb.status()).toBe(200);
      for (const [body, longSide] of [
        [await display.body(), 1920],
        [await thumb.body(), 400],
        [entries.get(fixture.compactName)!, 1920],
      ] as const) {
        expect(await observe(page, body)).toEqual({
          width: (longSide * fixture.width) / 2,
          height: (longSide * fixture.height) / 2,
          colors: fixture.colors,
        });
      }
      const download = await page.request.get(root + `/photos/${photo.id}/download`);
      const original = await page.request.get((await download.json()).url);
      expect(original.status()).toBe(200);
      expect(await original.body()).toEqual(fixture.bytes);
    }

    const screenshots = process.env.PIXSHAR_SCREENSHOTS;
    if (screenshots) {
      await page
        .getByRole("button", { name: /open photo/i })
        .first()
        .waitFor();
      await page.waitForFunction(() =>
        Array.from(document.querySelectorAll("img")).some((img) => img.naturalWidth > 100),
      );
      await page.screenshot({
        path: join(screenshots, "12-exif-orientation.png"),
        animations: "disabled",
      });
    }
  } finally {
    await apiDeleteEvent(admin, event.id);
  }
});
