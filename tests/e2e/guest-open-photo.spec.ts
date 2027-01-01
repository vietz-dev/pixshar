import { expect, test as base, type Page } from "@playwright/test";
import {
  WEB,
  apiAddPhoto,
  apiCreateEvent,
  apiDeleteEvent,
  apiDeletePhoto,
  apiSignIn,
  uniqueSlug,
} from "./helpers.js";

const password = "gallery-pass-123";
const files = {
  first: "tests/fixtures/media/parity.jpg",
  second: "tests/fixtures/media/exif-2.jpg",
  third: "tests/fixtures/media/exif-6.jpg",
};
const removed = "This photo was removed from the album.";

const test = base.extend<{ owner: string; album: { id: string; slug: string } }>({
  owner: async ({ browserName: _ }, use) => use(await apiSignIn()),
  album: async ({ owner }, use) => {
    const album = await apiCreateEvent(owner, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("guest-open-photo"),
      password,
    });
    try {
      await use(album);
    } finally {
      await apiDeleteEvent(owner, album.id);
    }
  },
});
test.describe.configure({ timeout: 60_000 });

async function unlock(page: Page, slug: string) {
  await page.context().clearCookies();
  const response = await page.request.post(`${WEB}/api/gallery/${slug}/unlock`, {
    data: { password },
  });
  expect(response.status()).toBe(200);
}

const tiles = (page: Page) => page.getByRole("button", { name: /^Open photo by/ });
const viewer = (page: Page) => page.getByRole("dialog");
const picture = (page: Page) => viewer(page).getByRole("img", { name: "Photo", exact: true });
// A rendition's storage key names its photo.
const shows = (page: Page, photoId: string) =>
  expect(picture(page)).toHaveAttribute("src", new RegExp(`/${photoId}/`));

// PIXS-71 finding 2: an upload moved every photo one place on and swapped the one a guest was looking at.
test("A guest's open photo stays when another photo arrives", async ({ page, owner, album }) => {
  const first = await apiAddPhoto(owner, album.id, files.first);
  await unlock(page, album.slug);
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await tiles(page).first().click();
  await shows(page, first);

  const second = await apiAddPhoto(owner, album.id, files.second);

  await expect(viewer(page).getByText("2 / 2", { exact: true })).toBeVisible();
  await shows(page, first);
  await page.keyboard.press("ArrowLeft");
  await expect(viewer(page).getByText("1 / 2", { exact: true })).toBeVisible();
  await shows(page, second);
});

// PIXS-71 finding 2: a deleted photo stayed with guests until they reloaded the page.
test("A photo the owner deletes leaves the guest's view and grid without a reload", async ({
  page,
  owner,
  album,
}) => {
  const first = await apiAddPhoto(owner, album.id, files.first);
  const second = await apiAddPhoto(owner, album.id, files.second);
  const third = await apiAddPhoto(owner, album.id, files.third);
  await unlock(page, album.slug);
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await expect(tiles(page)).toHaveCount(3);
  await tiles(page).nth(1).click();
  await shows(page, second);

  await apiDeletePhoto(owner, album.id, second);

  await expect(viewer(page).getByText(removed)).toBeVisible();
  await expect(picture(page)).toHaveCount(0);
  await expect(viewer(page).getByRole("button", { name: "Download" })).toHaveCount(0);
  await page.keyboard.press("ArrowRight");
  await shows(page, first);
  await page.keyboard.press("ArrowRight");
  await shows(page, third);
  await page.keyboard.press("Escape");
  await expect(viewer(page)).toHaveCount(0);
  await expect(tiles(page)).toHaveCount(2);
});

// PIXS-71 finding 2: Download of a deleted photo got a 404 and the guest saw nothing happen.
test("Downloading a deleted photo says that it was removed", async ({ page, owner, album }) => {
  const photo = await apiAddPhoto(owner, album.id, files.first);
  await unlock(page, album.slug);
  // Without a live feed the page cannot learn of the deletion before the guest presses Download.
  // An event source gives up on a 204, after one refresh that has to finish before the deletion.
  await page.route("**/photos/stream", (route) => route.fulfill({ status: 204 }));
  const loads: string[] = [];
  page.on("requestfinished", (request) => {
    if (request.url() === `${WEB}/api/gallery/${album.slug}`) loads.push(request.url());
  });
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await expect.poll(() => loads.length).toBe(2);
  await tiles(page).first().click();
  await shows(page, photo);
  await apiDeletePhoto(owner, album.id, photo);
  await shows(page, photo);

  const refused = page.waitForResponse((response) => response.url().endsWith(`/${photo}/download`));
  await viewer(page).getByRole("button", { name: "Download" }).click();

  expect((await refused).status()).toBe(404);
  await expect(viewer(page).getByText(removed)).toBeVisible();
});
