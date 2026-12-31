import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const DANGER = "rgb(220, 38, 38)";
const SUCCESS = "rgb(22, 163, 74)";

test.describe.configure({ timeout: 60_000 });

// A failed upload must not look finished: the green check mark is only for complete uploads.
for (const role of ["owner", "guest"] as const) {
  test(`${role} sees a failure mark until every photo is uploaded`, async ({ page }) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("upload-failure"),
      password,
    });
    const uploadSettled = () =>
      page.waitForResponse((response) => response.url().endsWith("/complete"));
    try {
      let puts = 0;
      await page.route(
        (url) => url.searchParams.has("X-Amz-Signature"),
        (route) =>
          route.request().method() === "PUT" && ++puts === 1
            ? route.abort("connectionreset")
            : route.continue(),
      );
      if (role === "owner") {
        await page.goto(`${WEB}/admin/events/${event.id}`);
      } else {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${event.slug}`);
        await page.locator('input[type="password"]').fill(password);
        await page.getByRole("button", { name: "Unlock gallery" }).click();
        await page.getByRole("button", { name: "Upload your photos" }).click();
      }
      const firstAttempt = uploadSettled();
      await page
        .locator('input[type="file"]')
        .setInputFiles(
          ["parity.jpg", "exif-2.jpg", "exif-6.jpg"].map((name) => `tests/fixtures/media/${name}`),
        );
      if (role === "guest") await page.getByRole("button", { name: "Upload 3 photos" }).click();
      await firstAttempt;

      const mark = page.getByTestId("upload-result-mark");
      await expect(page.getByText("2 uploaded · 1 failed", { exact: true })).toBeVisible();
      await expect(mark).toHaveCSS("color", DANGER);
      const failureDrawing = await mark.innerHTML();

      const retry = uploadSettled();
      await page.getByRole("button", { name: "Retry", exact: true }).click();
      await retry;
      await expect(page.getByText("All 3 photos uploaded", { exact: true })).toBeVisible();
      await expect(mark).toHaveCSS("color", SUCCESS);
      expect(await mark.innerHTML()).not.toBe(failureDrawing);
    } finally {
      await apiDeleteEvent(cookie, event.id);
    }
  });

  test(`${role} leaves a successful PUT awaiting confirmation after a completion outage`, async ({
    page,
  }) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Garden wedding",
      slug: uniqueSlug("upload-confirmation"),
      password,
    });
    const complete =
      role === "owner"
        ? `/api/upload/events/${event.id}/photos/complete`
        : `/api/gallery/${event.slug}/upload/complete`;
    try {
      await page.route(
        `**${complete}`,
        (route) =>
          role === "owner"
            ? route.abort("connectionreset")
            : route.fulfill({ status: 503, json: { error: "Service unavailable" } }),
        { times: 1 },
      );
      if (role === "owner") {
        await page.goto(`${WEB}/admin/events/${event.id}`);
      } else {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${event.slug}`);
        await page.locator('input[type="password"]').fill(password);
        await page.getByRole("button", { name: "Unlock gallery" }).click();
        await page.getByRole("button", { name: "Upload your photos" }).click();
      }
      const put = page.waitForResponse(
        (response) =>
          response.request().method() === "PUT" &&
          new URL(response.url()).searchParams.has("X-Amz-Signature"),
      );
      const interruption =
        role === "owner"
          ? page.waitForEvent("requestfailed", (request) => request.url().endsWith(complete))
          : page.waitForResponse(
              (response) => response.url().endsWith(complete) && response.status() === 503,
            );
      await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
      if (role === "guest") await page.getByRole("button", { name: "Upload 1 photo" }).click();
      expect((await put).ok()).toBe(true);
      await interruption;
      await expect(page.getByText("1 photo awaiting confirmation", { exact: true })).toBeVisible();
      await expect(page.getByRole("button", { name: "Retry", exact: true })).toHaveCount(0);
    } finally {
      await apiDeleteEvent(cookie, event.id);
    }
  });
}
