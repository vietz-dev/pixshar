import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe.configure({ timeout: 90_000 });

// Cancel should leave a truthful partial result and a way to continue or clear it.
for (const role of ["owner", "guest"] as const) {
  test(`${role} can act on the partial result after cancelling an upload`, async ({
    page,
    browser,
  }) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("upload-cancel"),
      password,
    });
    const releasePuts = Promise.withResolvers<void>();
    try {
      if (role === "owner") {
        await page.goto(`${WEB}/admin/events/${event.id}`);
      } else {
        await page.context().clearCookies();
        await page.setViewportSize({ width: 320, height: 568 });
        await page.goto(`${WEB}/gallery/${event.slug}`);
        await page.locator('input[type="password"]').fill(password);
        await page.getByRole("button", { name: "Unlock gallery" }).click();
        await page.getByRole("button", { name: "Upload your photos" }).click();
      }

      const jpeg = await readFile("tests/fixtures/media/parity.jpg");
      const photos = Array.from({ length: 12 }, (_, i) => ({
        name: `Photo ${i + 1}.jpg`,
        mimeType: "image/jpeg",
        buffer: Buffer.concat([jpeg, Buffer.from(`Pixshar photo ${i + 1}`)]),
      }));
      const secondGroup = Promise.withResolvers<void>();
      let puts = 0;
      await page.route(
        (url) => url.searchParams.has("X-Amz-Signature"),
        async (route) => {
          if (route.request().method() === "PUT" && ++puts > 4 && puts <= 8) {
            secondGroup.resolve();
            await releasePuts.promise;
          }
          await route.continue();
        },
      );
      await page.locator('input[type="file"]').setInputFiles(photos);
      if (role === "guest") await page.getByRole("button", { name: "Upload 12 photos" }).click();
      await secondGroup.promise;
      const uploading = page.getByText(/^Uploading \d+ of 12 photos$/);
      await expect(uploading).toHaveText("Uploading 4 of 12 photos");
      await page.getByRole("button", { name: "Cancel", exact: true }).click();
      releasePuts.resolve();

      await expect(uploading).toBeHidden({ timeout: 8_000 });
      const result = page.getByText("8 uploaded, 4 not uploaded", { exact: true });
      await expect(result).toBeVisible();
      expect(puts).toBe(8);
      await expect(page.getByRole("button", { name: "Cancel", exact: true })).toBeHidden();
      const clear = page.getByRole("button", { name: "Clear", exact: true });
      await expect(clear).toBeEnabled();
      if (role === "owner") {
        await page.getByRole("button", { name: "Upload details" }).click();
        const firstPhoto = page.getByText("Photo 1.jpg", { exact: true });
        const lastPhoto = page.getByText("Photo 12.jpg", { exact: true });
        await expect(firstPhoto.locator("..").getByText("Done", { exact: true })).toBeVisible();
        await expect(
          lastPhoto.locator("..").getByText("Not uploaded", { exact: true }),
        ).toBeVisible();

        const resumed = page.waitForRequest((request) =>
          request.url().endsWith(`/api/upload/events/${event.id}/photos/init`),
        );
        await page.getByRole("button", { name: "Continue upload" }).click();
        const { files }: { files: { fileName: string }[] } = (await resumed).postDataJSON();
        expect(files.map(({ fileName }) => fileName)).toEqual(
          photos.slice(8).map(({ name }) => name),
        );
        await expect(page.getByText("All 12 photos uploaded")).toBeVisible();
      } else {
        await expect(page.getByRole("button", { name: "Upload 4 photos" })).toBeEnabled();

        // Stated intent: a cancelled upload leaves nobody a lasting notice.
        const owner = await browser.newPage();
        const otherGuest = await browser.newPage({ storageState: undefined });
        try {
          await owner.goto(`${WEB}/admin/events/${event.id}`);
          await expect(owner.getByText("8 total", { exact: true })).toBeVisible();
          // The notice stays true until the worker has finished the eight photos that were sent.
          await expect(owner.getByText(/^Processing \d+ of \d+ photos$/)).toBeHidden({
            timeout: 60_000,
          });
          await otherGuest.goto(`${WEB}/gallery/${event.slug}`);
          await otherGuest.locator('input[type="password"]').fill(password);
          await otherGuest.getByRole("button", { name: "Unlock gallery" }).click();
          await expect(otherGuest.getByText("8 photos", { exact: true })).toBeVisible({
            timeout: 20_000,
          });
          await expect(otherGuest.getByText(/^Your upload is being processed/)).toBeHidden();
        } finally {
          await owner.close();
          await otherGuest.close();
        }
      }
      await clear.click();
      await expect(clear).toBeHidden();
      await expect(result).toBeHidden();
    } finally {
      releasePuts.resolve();
      await apiDeleteEvent(cookie, event.id);
    }
  });
}
