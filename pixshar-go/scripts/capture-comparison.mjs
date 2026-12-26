import assert from "node:assert/strict";
import { mkdir, readFile } from "node:fs/promises";
import { join } from "node:path";
import { chromium } from "@playwright/test";

const [fixturePath, output] = process.argv.slice(2);
assert(fixturePath && output, "Usage: capture-comparison.mjs comparison.json output-directory");
const { admin, gallery } = JSON.parse(await readFile(fixturePath, "utf8"));
await mkdir(output, { recursive: true });

async function waitForPhotos(page) {
  const first = page.locator("img[src^='http']").first();
  await first.scrollIntoViewIfNeeded();
  await page.waitForFunction(() =>
    [...document.images].some(
      (image) =>
        /^https?:/.test(image.currentSrc) &&
        image.complete &&
        image.naturalWidth > 1 &&
        Number(getComputedStyle(image).opacity) > 0.99,
    ),
  );
  await page.evaluate(() => window.scrollTo(0, 0));
}

const browser = await chromium.launch();
try {
  for (const [size, profile] of [
    ["desktop", { viewport: { width: 1440, height: 940 }, locale: "en-US" }],
    [
      "mobile",
      { viewport: { width: 390, height: 844 }, locale: "de-DE", isMobile: true, hasTouch: true },
    ],
  ]) {
    const context = await browser.newContext(profile);
    try {
      const page = await context.newPage();
      await page.goto(new URL("/auth/login", admin).href);
      await page.locator("input[type=email]").fill("admin@example.com");
      await page.locator("input[type=password]").fill("changeme");
      await page.locator("input[type=password]").press("Enter");
      await page.waitForURL("**/admin");
      await page.goto(admin);
      await page.getByText("Pixshar Comparison", { exact: true }).first().waitFor();
      await page.screenshot({ path: join(output, `admin-${size}.png`), animations: "disabled" });

      await context.clearCookies();
      await page.goto(gallery);
      await page.locator("input[type=password]").fill("gallery-fixture");
      await page.screenshot({
        path: join(output, `guest-gate-${size}.png`),
        animations: "disabled",
      });
      await page.locator("input[type=password]").press("Enter");
      await page.waitForURL("**/view");
      await waitForPhotos(page);
      await page.screenshot({ path: join(output, `guest-${size}.png`), animations: "disabled" });

      await page.goto(gallery + "/download");
      await page.locator("a[download]").first().waitFor();
      await page.screenshot({
        path: join(output, `guest-download-${size}.png`),
        animations: "disabled",
      });
    } finally {
      await context.close();
    }
  }
} finally {
  await browser.close();
}
