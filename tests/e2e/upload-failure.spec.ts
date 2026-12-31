import { expect, test, type Page } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const DANGER = "rgb(220, 38, 38)";
const SUCCESS = "rgb(22, 163, 74)";

test.describe.configure({ timeout: 60_000 });

async function openAlbumUpload(
  page: Page,
  role: "owner" | "guest",
  event: { id: string; slug: string },
  password: string,
) {
  if (role === "owner") {
    await page.goto(`${WEB}/admin/events/${event.id}`);
  } else {
    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${event.slug}`);
    await page.locator('input[type="password"]').fill(password);
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await page.getByRole("button", { name: "Upload your photos" }).click();
  }
}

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
      await openAlbumUpload(page, role, event, password);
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

  for (const sessionLost of [false, true]) {
    test(`${role} leaves a successful PUT awaiting confirmation after ${sessionLost ? "session expiry" : "a completion outage"}`, async ({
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
          async (route) => {
            if (sessionLost) {
              await page.context().clearCookies();
              const response = await route.fetch({
                headers: { ...(await route.request().allHeaders()), cookie: "" },
              });
              await route.fulfill({ response });
            } else if (role === "owner") {
              await route.abort("connectionreset");
            } else {
              await route.fulfill({ status: 503, json: { error: "Service unavailable" } });
            }
          },
          { times: 1 },
        );
        await openAlbumUpload(page, role, event, password);
        const put = page.waitForResponse(
          (response) =>
            response.request().method() === "PUT" &&
            new URL(response.url()).searchParams.has("X-Amz-Signature"),
        );
        const interruption =
          role === "owner" && !sessionLost
            ? page.waitForEvent("requestfailed", (request) => request.url().endsWith(complete))
            : page.waitForResponse(
                (response) =>
                  response.url().endsWith(complete) &&
                  response.status() === (sessionLost ? 401 : 503),
              );
        await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
        if (role === "guest") await page.getByRole("button", { name: "Upload 1 photo" }).click();
        expect((await put).ok()).toBe(true);
        await interruption;
        if (sessionLost) {
          await expect(
            page.getByText("Your session has ended or this album is no longer available.", {
              exact: true,
            }),
          ).toBeVisible();
        }
        await expect(
          page.getByText("1 photo awaiting confirmation", { exact: true }),
        ).toBeVisible();
        await expect(page.getByRole("button", { name: "Retry", exact: true })).toHaveCount(0);
        if (role === "guest") {
          await expect(page.getByRole("button", { name: "Upload 1 photo" })).toHaveCount(0);
        }
      } finally {
        await apiDeleteEvent(cookie, event.id);
      }
    });
  }

  test(`${role} can tell unsent photos from staged photos after stopping`, async ({ page }) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Garden wedding",
      slug: uniqueSlug("upload-stopped-confirmation"),
      password,
    });
    const fourthPut = Promise.withResolvers<void>();
    const releasePut = Promise.withResolvers<void>();
    const root =
      role === "owner"
        ? `/api/upload/events/${event.id}/photos`
        : `/api/gallery/${event.slug}/upload`;
    try {
      await openAlbumUpload(page, role, event, password);
      let puts = 0;
      await page.route(
        (url) => url.searchParams.has("X-Amz-Signature"),
        async (route) => {
          if (route.request().method() === "PUT" && ++puts === 4) {
            fourthPut.resolve();
            await releasePut.promise;
          }
          await route.continue();
        },
      );
      await page.route(
        `**${root}/complete`,
        (route) => route.fulfill({ status: 503, json: { error: "Service unavailable" } }),
        { times: 1 },
      );
      const files = ["parity.jpg", "parity.png", "parity.webp", "exif-2.jpg", "exif-6.jpg"];
      await page
        .locator('input[type="file"]')
        .setInputFiles(files.map((file) => `tests/fixtures/media/${file}`));
      if (role === "guest") await page.getByRole("button", { name: "Upload 5 photos" }).click();
      await fourthPut.promise;
      await expect(page.getByText("Uploading 3 of 5 photos", { exact: true })).toBeVisible();
      await page.getByRole("button", { name: "Cancel", exact: true }).click();
      releasePut.resolve();
      const stopped = page.getByRole("status").filter({ hasText: "Upload stopped" });
      await expect(stopped).toContainText("0 uploaded, 1 not uploaded");
      await expect(
        page.getByText("The gallery will check 4 photos you already sent. Don’t resend them yet.", {
          exact: true,
        }),
      ).toBeVisible();

      const resumed = page.waitForRequest((request) => request.url().endsWith(`${root}/init`));
      await page
        .getByRole("button", {
          name: role === "owner" ? "Continue upload" : "Upload 1 photo",
          exact: true,
        })
        .click();
      const { files: resumedFiles }: { files: { fileName: string }[] } = (
        await resumed
      ).postDataJSON();
      expect(resumedFiles.map(({ fileName }) => fileName)).toEqual(files.slice(4));
      await expect(page.getByText("4 photos awaiting confirmation", { exact: true })).toBeVisible();
    } finally {
      releasePut.resolve();
      await apiDeleteEvent(cookie, event.id);
    }
  });
}
