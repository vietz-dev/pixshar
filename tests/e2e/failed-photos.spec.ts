import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe.configure({ timeout: 60_000 });

// Stated intent: the owner can remove failed photos, and their notice goes for everyone.
test("owner removes a broken photo and the guests' notice with it", async ({ page, browser }) => {
  const cookie = await apiSignIn();
  const password = "gallery-pass-123";
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("failed-photos"),
    password,
  });
  const guestContext = await browser.newContext({ storageState: undefined });
  try {
    const guest = await guestContext.newPage();
    await guest.goto(`${WEB}/gallery/${event.slug}`);
    await guest.locator('input[type="password"]').fill(password);
    await guest.getByRole("button", { name: "Unlock gallery" }).click();
    const guestNotice = guest.getByText("1 uploaded photo could not be processed");

    await page.goto(`${WEB}/admin/events/${event.id}`);
    const jpeg = await readFile("tests/fixtures/media/parity.jpg");
    await page.locator('input[type="file"]').setInputFiles({
      name: "IMG_0042.jpg",
      mimeType: "image/jpeg",
      buffer: jpeg.subarray(0, jpeg.length / 2),
    });
    const ownerNotice = page.getByText("1 photo failed to process", {
      exact: true,
    });
    await expect(ownerNotice).toBeVisible({ timeout: 20_000 });
    await expect(guestNotice).toBeVisible();

    await page.getByRole("button", { name: "Retry failed" }).click();
    await expect(page.getByText(/^These photos can’t be retried/)).toBeVisible();
    await page.getByRole("button", { name: "Remove", exact: true }).click();
    const question = page.getByRole("alertdialog", {
      name: "Remove 1 failed photo?",
    });
    await question.getByRole("button", { name: "Remove", exact: true }).click();
    await expect(ownerNotice).toBeHidden();
    await expect(guestNotice).toBeHidden();
    await expect(page.getByText("0 total", { exact: true })).toBeVisible();
  } finally {
    await guestContext.close();
    await apiDeleteEvent(cookie, event.id);
  }
});
