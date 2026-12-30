import { expect, test as base, type Route } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const photo = "tests/fixtures/media/parity.jpg";
const password = "gallery-pass-123";
const test = base.extend<{ album: { id: string; slug: string } }>({
  album: async ({ browserName }, use) => {
    const cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug(`upload-renewal-${browserName}`),
      password,
    });
    try {
      await use(album);
    } finally {
      await apiDeleteEvent(cookie, album.id);
    }
  },
});
test.describe.configure({ timeout: 60_000 });

const isSigned = (url: URL) => url.searchParams.has("X-Amz-Signature");

function refuseExpiredPut(route: Route) {
  return route.fulfill({
    status: 403,
    headers: { "Access-Control-Allow-Origin": WEB },
    contentType: "application/xml",
    body: "<Error><Code>AccessDenied</Code><Message>Request has expired</Message></Error>",
  });
}

// A storage expiry during a long owner upload should not require a manual retry.
test("Renews refused upload links together and leaves successful photos alone", async ({
  page,
  album,
}) => {
  // A browser clock ahead of storage should not renew links that are still fresh.
  await page.clock.setFixedTime(new Date("2040-04-01T00:00:00Z"));
  const initRequests: string[][] = [];
  const expiredKeys = new Set<string>();
  await page.route(`**/api/upload/events/${album.id}/photos/init`, async (route) => {
    const { files } = route.request().postDataJSON() as { files: { fileName: string }[] };
    initRequests.push(files.map(({ fileName }) => fileName));
    const response = await route.fetch();
    if (initRequests.length === 1) {
      const { photos } = (await response.json()) as { photos: { uploadUrl: string }[] };
      for (const { uploadUrl } of photos.slice(0, 2)) {
        expiredKeys.add(new URL(uploadUrl).pathname);
      }
    }
    await route.fulfill({ response });
  });
  await page.route(isSigned, (route) =>
    route.request().method() === "PUT" &&
    expiredKeys.delete(new URL(route.request().url()).pathname)
      ? refuseExpiredPut(route)
      : route.continue(),
  );

  await page.goto(`${WEB}/admin/events/${album.id}`);
  await Promise.all([
    page.waitForResponse((response) =>
      response.url().endsWith(`/api/upload/events/${album.id}/photos/complete`),
    ),
    page
      .locator('input[type="file"]')
      .setInputFiles([photo, "tests/fixtures/media/exif-2.jpg", "tests/fixtures/media/exif-6.jpg"]),
  ]);
  await expect(page.getByText("All 3 photos uploaded")).toBeVisible();
  expect(initRequests).toEqual([
    ["parity.jpg", "exif-2.jpg", "exif-6.jpg"],
    ["parity.jpg", "exif-2.jpg"],
  ]);
});

// A refused replacement must stop rather than repeatedly consuming upload starts.
test("Reports failure after storage also refuses the renewed link", async ({ page, album }) => {
  let puts = 0;
  await page.route(isSigned, (route) => {
    if (route.request().method() !== "PUT") return route.continue();
    puts += 1;
    return refuseExpiredPut(route);
  });

  await page.goto(`${WEB}/admin/events/${album.id}`);
  await page.locator('input[type="file"]').setInputFiles(photo);
  await expect(page.getByText("0 uploaded · 1 failed")).toBeVisible({ timeout: 15_000 });
  expect(puts).toBe(2);
});

// A queued guest photo about to expire needs a new attempt, including its completion token.
test("Replaces a nearly expired guest link before sending and completes the new attempt", async ({
  page,
  album,
}) => {
  await page.context().clearCookies();
  const unlock = await page.request.post(`${WEB}/api/gallery/${album.slug}/unlock`, {
    data: { password },
  });
  expect(unlock.status()).toBe(200);
  const attempts: { id: string; uploadUrl: string; uploadToken: string }[] = [];
  const puts: string[] = [];
  await page.route(`**/api/gallery/${album.slug}/upload/init`, async (route) => {
    const response = await route.fetch();
    const { photos } = (await response.json()) as { photos: typeof attempts };
    attempts.push(...photos);
    const headers = response.headers();
    if (attempts.length === 1) {
      // Deliver the first reservation in its final seconds without altering the signed URL.
      headers.date = new Date(Date.parse(headers.date) + 14 * 60_000 + 59_000).toUTCString();
    }
    await route.fulfill({ response, headers });
  });
  await page.route(isSigned, (route) => {
    if (route.request().method() === "PUT") puts.push(route.request().url());
    return route.continue();
  });

  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await page.getByRole("button", { name: "Upload your photos" }).click();
  await page.locator('input[type="file"]').setInputFiles(photo);
  const [completed] = await Promise.all([
    page.waitForResponse((response) =>
      response.url().endsWith(`/api/gallery/${album.slug}/upload/complete`),
    ),
    page.getByRole("button", { name: "Upload 1 photo" }).click(),
  ]);
  expect(completed.status()).toBe(202);
  expect(attempts).toHaveLength(2);
  const [original, renewed] = attempts;
  expect(renewed.uploadToken).not.toBe(original.uploadToken);
  expect(puts).toEqual([renewed.uploadUrl]);
  expect(completed.request().postDataJSON()).toEqual({
    photoIds: [renewed.id],
    uploadTokens: { [renewed.id]: renewed.uploadToken },
  });
  await expect(page.getByRole("button", { name: "Close", exact: true })).toBeVisible();
});
