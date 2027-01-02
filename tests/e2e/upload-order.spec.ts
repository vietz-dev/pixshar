import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { expect, test as base } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const password = "gallery-pass-123";
const test = base.extend<{ album: { id: string; slug: string } }>({
  album: async ({ browserName }, use) => {
    const cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug(`upload-order-${browserName}`),
      password,
    });
    try {
      await use(album);
    } finally {
      await apiDeleteEvent(cookie, album.id);
    }
  },
});
test.describe.configure({ timeout: 90_000 });

async function pickedPhotos(count: number) {
  const jpeg = await readFile("tests/fixtures/media/parity.jpg");
  return Array.from({ length: count }, (_, index) => {
    const name = `IMG_${String(index + 1).padStart(4, "0")}.jpg`;
    return { name, mimeType: "image/jpeg", buffer: Buffer.concat([jpeg, Buffer.from(name)]) };
  });
}

// Source: the photos of one upload must show in the order picked. They finish processing in any order, and an open album adds each as it finishes.
test("An open album keeps a guest's photos in the order picked as they arrive", async ({
  page,
  album,
}) => {
  await page.context().clearCookies();
  const unlock = await page.request.post(`${WEB}/api/gallery/${album.slug}/unlock`, {
    data: { password },
  });
  expect(unlock.status()).toBe(200);
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await page.getByRole("button", { name: "Upload your photos" }).click();
  await page.locator('input[type="file"]').setInputFiles(await pickedPhotos(10));
  const [init] = await Promise.all([
    page.waitForResponse((response) => response.url().endsWith("/upload/init")),
    page.getByRole("button", { name: "Upload 10 photos" }).click(),
  ]);
  const { photos } = (await init.json()) as { photos: { id: string }[] };
  const shown = () =>
    page
      .locator("[data-group] img")
      .evaluateAll((images: HTMLImageElement[]) => [
        ...new Set(
          images.flatMap(({ src }) => (src.startsWith("http") ? src.split("/").at(-2)! : [])),
        ),
      ]);
  await expect.poll(async () => (await shown()).length, { timeout: 45_000 }).toBe(10);
  expect(await shown()).toEqual(photos.map(({ id }) => id));
});

// Source: the photos of one upload must show in the order picked. The browser sends 200 photos per request, so this upload needs a second one.
test("Retrying the rest of a large upload keeps it in the order picked", async ({
  page,
  album,
}) => {
  const files = await pickedPhotos(203);
  let starts = 0;
  await page.route(`**/api/upload/events/${album.id}/photos/init`, (route) => {
    starts += 1;
    return starts === 2 ? route.abort() : route.continue();
  });
  await page.goto(`${WEB}/admin/events/${album.id}`);
  await page.locator('input[type="file"]').setInputFiles(files);
  await expect(page.getByText("200 uploaded · 3 failed")).toBeVisible({ timeout: 60_000 });
  await page.getByRole("button", { name: /retry/i }).first().click();
  await expect.poll(() => starts).toBe(3);

  const picked = files.map(({ buffer }) => createHash("sha256").update(buffer).digest("hex"));
  await expect
    .poll(async () => {
      const response = await page.request.get(`${WEB}/api/events/${album.id}`);
      const { photos } = (await response.json()) as { photos: { fileHash: string }[] };
      return photos.map(({ fileHash }) => picked.indexOf(fileHash) + 1);
    })
    .toEqual(picked.map((_, index) => index + 1));
});
