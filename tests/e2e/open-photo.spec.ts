import { expect as baseExpect, test as base, type Page } from "@playwright/test";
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
      slug: uniqueSlug("open-photo"),
      password,
    });
    try {
      await use(album);
    } finally {
      await apiDeleteEvent(owner, album.id);
    }
  },
});
// On a busy machine opening an album takes longer than the usual 5 seconds.
test.describe.configure({ timeout: 90_000 });
const expect = baseExpect.configure({ timeout: 20_000 });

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
function countLoads(page: Page, url: string) {
  let loads = 0;
  page.on("requestfinished", (request) => {
    if (request.url() === url) loads += 1;
  });
  return () => loads;
}
// A rendition's storage key names its photo.
const shows = (page: Page, photoId: string) =>
  expect(picture(page)).toHaveAttribute("src", new RegExp(`/${photoId}/`));

// Found in an end-to-end review: an upload swapped the photo a guest was looking at.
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

// Found in the same review: a deleted photo stayed with guests until they reloaded the page.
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

// Found in the same review: Download of a deleted photo got a 404 and the guest saw nothing.
test("Downloading a deleted photo says that it was removed", async ({ page, owner, album }) => {
  const photo = await apiAddPhoto(owner, album.id, files.first);
  await unlock(page, album.slug);
  // Without a live feed the page cannot learn of the deletion before the guest presses Download.
  // An event source gives up on a 204, after one refresh that has to finish before the deletion.
  await page.route("**/photos/stream", (route) => route.fulfill({ status: 204 }));
  const loads = countLoads(page, `${WEB}/api/gallery/${album.slug}`);
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await expect.poll(loads).toBe(2);
  await tiles(page).first().click();
  await shows(page, photo);
  await apiDeletePhoto(owner, album.id, photo);
  await shows(page, photo);

  const refused = page.waitForResponse((response) => response.url().endsWith(`/${photo}/download`));
  await viewer(page).getByRole("button", { name: "Download" }).click();

  expect((await refused).status()).toBe(404);
  await expect(viewer(page).getByText(removed)).toBeVisible();
});

// Left open by the same review's fix: a refused download showed the guest nothing at all.
test("A download refused for too many in a minute says so", async ({ page, owner, album }) => {
  const photo = await apiAddPhoto(owner, album.id, files.first);
  await unlock(page, album.slug);
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await tiles(page).first().click();
  await shows(page, photo);
  const link = `${WEB}/api/gallery/${album.slug}/photos/${photo}/download`;
  const spendLimit = async () => {
    const answers = await Promise.all(Array.from({ length: 20 }, () => page.request.get(link)));
    return answers.map((answer) => answer.status());
  };
  await expect.poll(spendLimit).toContain(429);

  await viewer(page).getByRole("button", { name: "Download" }).click();

  await expect(
    page.getByText(
      "Too many photos were downloaded in the last minute. Wait a minute, then try again.",
    ),
  ).toBeVisible();
  await shows(page, photo);
});

async function confirmDelete(page: Page) {
  await viewer(page).getByRole("button", { name: "Delete", exact: true }).click();
  await page.getByRole("alertdialog").getByRole("button", { name: "Delete photo" }).click();
}

// Left open by the same fix: confirming Delete closed the owner's full-size view every time.
test("The owner deletes one photo after another without leaving the full-size view", async ({
  page,
  owner,
  album,
}) => {
  const first = await apiAddPhoto(owner, album.id, files.first);
  const second = await apiAddPhoto(owner, album.id, files.second);
  const third = await apiAddPhoto(owner, album.id, files.third);
  await page.goto(`${WEB}/admin/events/${album.id}`);
  await tiles(page).nth(1).click();
  await shows(page, second);

  await confirmDelete(page);
  await shows(page, first);
  await expect(viewer(page).getByText("2 / 2", { exact: true })).toBeVisible();

  await confirmDelete(page);
  await shows(page, third);
  await expect(viewer(page).getByText("1 / 1", { exact: true })).toBeVisible();

  await confirmDelete(page);
  await expect(viewer(page)).toHaveCount(0);
  await expect(tiles(page)).toHaveCount(0);
});

// Left open by the same fix: only guests' pages dropped a photo deleted elsewhere.
test("A photo deleted in another window leaves the owner's page and selection", async ({
  page,
  owner,
  album,
}) => {
  const first = await apiAddPhoto(owner, album.id, files.first);
  const second = await apiAddPhoto(owner, album.id, files.second);
  await apiAddPhoto(owner, album.id, files.third);
  await page.goto(`${WEB}/admin/events/${album.id}`);
  await tiles(page).nth(1).click();
  await shows(page, second);

  await apiDeletePhoto(owner, album.id, second);

  await expect(viewer(page).getByText(removed)).toBeVisible();
  await page.keyboard.press("ArrowRight");
  await shows(page, first);
  await page.keyboard.press("Escape");
  await expect(tiles(page)).toHaveCount(2);

  await page.getByRole("button", { name: "Select", exact: true }).click();
  await page.getByRole("button", { name: "Select all" }).click();
  await expect(page.getByText("2 selected")).toBeVisible();
  await apiDeletePhoto(owner, album.id, first);
  await expect(page.getByText("1 selected")).toBeVisible();
});

// The live feed ends every few minutes and does not replay what happened before it is back.
test("A photo deleted while the owner's live feed was down is gone once it is back", async ({
  page,
  owner,
  album,
}) => {
  const photo = await apiAddPhoto(owner, album.id, files.first);
  await apiAddPhoto(owner, album.id, files.second);
  const status = `${WEB}/api/upload/events/${album.id}/photos/status`;
  const counts = await (await page.request.get(status)).text();
  const loads = countLoads(page, `${WEB}/api/events/${album.id}`);
  let reconnect = () => {};
  const deleted = new Promise<void>((resolve) => (reconnect = resolve));
  let feeds = 0;
  await page.route(`${status}/stream`, async (route) => {
    feeds += 1;
    if (feeds === 1) {
      await route.fulfill({
        contentType: "text/event-stream",
        body: `retry: 100\nevent: photo-status\ndata: ${counts}\n\n`,
      });
      return;
    }
    await deleted;
    await route.continue();
  });
  await page.goto(`${WEB}/admin/events/${album.id}`);
  // The first counts make the page load the album again, which has to finish before the deletion.
  await expect.poll(loads).toBe(2);
  await expect(tiles(page)).toHaveCount(2);

  await apiDeletePhoto(owner, album.id, photo);
  reconnect();

  await expect(tiles(page)).toHaveCount(1);
});
