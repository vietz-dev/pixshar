import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe.configure({ timeout: 90_000 });

const LINE = 200_000;
const PHOTOS = 4;
const PHOTO_BYTES = 1_200_000;

// Stated intent: upload speed and time left are measured.
test("shows the line's own speed and when the upload will really finish", async ({ page }) => {
  const cookie = await apiSignIn();
  const password = "gallery-pass-123";
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("upload-speed"),
    password,
  });
  try {
    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${event.slug}`);
    await page.locator('input[type="password"]').fill(password);
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await page.getByRole("button", { name: "Upload your photos" }).click();
    const jpeg = await readFile("tests/fixtures/media/parity.jpg");
    await page.locator('input[type="file"]').setInputFiles(
      Array.from({ length: PHOTOS }, (_, i) => ({
        name: `IMG_${i + 1}.jpg`,
        mimeType: "image/jpeg",
        buffer: Buffer.concat([jpeg, Buffer.alloc(PHOTO_BYTES - jpeg.length, i + 1)]),
      })),
    );
    const network = await page.context().newCDPSession(page);
    await network.send("Network.enable");
    await network.send("Network.emulateNetworkConditions", {
      offline: false,
      latency: 0,
      downloadThroughput: -1,
      uploadThroughput: LINE,
    });
    await page.getByRole("button", { name: `Upload ${PHOTOS} photos` }).click();

    await expect(page.getByText("Estimating time left", { exact: true })).toBeVisible();
    const figures = page.getByText(/^About (\d+) seconds left at (\d+) kB\/s$/);
    await expect(figures).toBeVisible({ timeout: 15_000 });
    const [, secondsLeft, speed] = (await figures.textContent())!.match(/(\d+)\D+(\d+)/)!;
    const readAt = Date.now();
    expect(Number(speed) * 1_000).toBeGreaterThan(LINE * 0.7);
    expect(Number(speed) * 1_000).toBeLessThan(LINE * 1.3);

    await expect(page.getByText(`All ${PHOTOS} photos uploaded`)).toBeVisible({
      timeout: 60_000,
    });
    const took = (Date.now() - readAt) / 1_000;
    expect(Number(secondsLeft)).toBeGreaterThan(took * 0.6);
    expect(Number(secondsLeft)).toBeLessThan(took * 1.4);
  } finally {
    await apiDeleteEvent(cookie, event.id);
  }
});
