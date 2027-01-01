import { expect, test as base, type Page, type Route } from "@playwright/test";
import { authedFetch, uploadAndProcessPhoto, type TestEvent } from "../api/helpers.js";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const password = "gallery-pass-123";
const test = base.extend<{ album: TestEvent }>({
  album: async ({ browserName }, use) => {
    const cookie = await apiSignIn();
    const name = "Hannah and Jonas";
    const album = await apiCreateEvent(cookie, {
      name,
      slug: uniqueSlug(`guest-access-${browserName}`),
      password,
    });
    try {
      await use({ ...album, name });
    } finally {
      await apiDeleteEvent(cookie, album.id);
    }
  },
});

// Guests carry no owner session.
test.use({ storageState: { cookies: [], origins: [] } });

async function unlock(page: Page, slug: string) {
  await page.goto(`${WEB}/gallery/${slug}`);
  await page.getByPlaceholder("Enter password").fill(password);
  await page.getByRole("button", { name: "Unlock gallery" }).click();
  await expect(page).toHaveURL(`${WEB}/gallery/${slug}/view`);
  await expect(page.getByRole("button", { name: "Upload your photos" })).toBeVisible();
}

// The password form sent guests forward again, so Back never left an unlocked gallery.
test("Back leaves the gallery after unlocking it and on the next visit", async ({
  page,
  album,
}) => {
  await page.goto("about:blank");
  await unlock(page, album.slug);
  await page.goBack();
  await expect(page).toHaveURL("about:blank");

  await page.goto(`${WEB}/gallery/${album.slug}`);
  await expect(page).toHaveURL(`${WEB}/gallery/${album.slug}/view`);
  await expect(page.getByRole("button", { name: "Upload your photos" })).toBeVisible();
  await page.goBack();
  await expect(page).toHaveURL("about:blank");
});

// After a password change, guests already inside kept a page whose uploads failed.
for (const liveUpdates of ["open", "blocked"] as const) {
  test(`A new gallery password sends a guest back to the form with live updates ${liveUpdates}`, async ({
    page,
    album,
  }) => {
    if (liveUpdates === "blocked") {
      await page.route("**/photos/stream", (route) => route.abort());
      await unlock(page, album.slug);
      // Only an open upload dialog checks the session without the stream.
      await page.getByRole("button", { name: "Upload your photos" }).click();
    } else {
      const stream = page.waitForResponse((response) => response.url().endsWith("/photos/stream"));
      await unlock(page, album.slug);
      expect((await stream).status()).toBe(200);
    }

    const changed = await authedFetch(`/api/events/${album.id}/password`, await apiSignIn(), {
      method: "PATCH",
      body: JSON.stringify({ password: "new-gallery-pass" }),
    });
    expect(changed.status).toBe(200);

    // The stream's 15-second heartbeat would notice too, but guests should not upload into an error until then.
    await expect(page.getByPlaceholder("Enter password")).toBeVisible({ timeout: 6_000 });
    await expect(page).toHaveURL(`${WEB}/gallery/${album.slug}`);
    await expect(page.getByText("Please enter the gallery password again.")).toBeVisible();
  });
}

// A venue's guests share one address and its load limit. Whoever it refused stayed on "Failed to load gallery".
for (const { name, path, api, opened } of [
  { name: "gallery", path: "", api: "", opened: "Upload your photos" },
  { name: "download page", path: "/download", api: "/download", opened: "Back to gallery" },
]) {
  test(`The ${name} opens by itself once the load limit allows it`, async ({ page, album }) => {
    await page.clock.install();
    const unlocked = await page.request.post(`${WEB}/api/gallery/${album.slug}/unlock`, {
      data: { password },
    });
    expect(unlocked.status()).toBe(200);

    let busy = true;
    let refusals = 0;
    await page.route(`**/api/gallery/${album.slug}${api}`, (route: Route) => {
      if (!busy) return route.continue();
      refusals += 1;
      return route.fulfill({
        status: 429,
        headers: { "Retry-After": "40" },
        json: { error: "Too many requests. Please try again later." },
      });
    });
    await page.route("**/download/stream", (route) => route.abort());

    await page.goto(`${WEB}/gallery/${album.slug}${path}`);
    await expect(page.getByText("Many people are opening this gallery right now.")).toBeVisible();
    const refusedWhileOpening = refusals;
    busy = false;

    await page.clock.runFor(39_000);
    expect(refusals).toBe(refusedWhileOpening);
    await expect(page.getByText("Many people are opening this gallery right now.")).toBeVisible();

    await page.clock.runFor(7_000);
    await expect(page.getByRole("button", { name: opened })).toBeVisible();
  });
}

// Masonry and Grid drew the same squares and differed only in their size.
test("The photo size choice makes the photos smaller", async ({ page, album }) => {
  test.setTimeout(60_000);
  await uploadAndProcessPhoto(await apiSignIn(), album);
  await unlock(page, album.slug);
  const photo = page.getByRole("button", { name: /^Open photo/ });
  await expect(photo).toBeVisible();
  const width = async () => (await photo.boundingBox())!.width;
  const large = await width();

  await page.getByRole("button", { name: "Small", exact: true }).click();
  await expect.poll(width).toBeLessThan(large);
  await page.getByRole("button", { name: "Large", exact: true }).click();
  await expect.poll(width).toBe(large);
});

// A placeholder in the color of typed text looked like a password someone had already entered.
test("A placeholder does not look like typed text", async ({ page, album }) => {
  await page.goto(`${WEB}/gallery/${album.slug}`);
  const colors = await page.getByPlaceholder("Enter password").evaluate((input) => ({
    placeholder: getComputedStyle(input, "::placeholder").color,
    typed: getComputedStyle(input).color,
  }));
  expect(colors.placeholder).not.toBe(colors.typed);
});
