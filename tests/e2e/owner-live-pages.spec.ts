/**
 * Intent: an owner works with several album pages and a Preview open at once, over plain HTTP, and comes
 * back to Preview from the ZIP page it opened.
 */
import { expect, test, type Page } from "@playwright/test";
import {
  WEB,
  apiAddPhoto,
  apiCreateEvent,
  apiDeleteEvent,
  apiSignIn,
  uniqueSlug,
} from "./helpers.js";

let cookie: string;
const albums: { id: string; slug: string }[] = [];

test.beforeAll(async () => {
  cookie = await apiSignIn();
  for (const name of ["Ceremony", "Party"]) {
    const album = await apiCreateEvent(cookie, {
      name,
      slug: uniqueSlug(name.toLowerCase()),
      password: "two-albums-one-day",
    });
    albums.push(album);
    await apiAddPhoto(cookie, album.id, "tests/fixtures/media/parity.jpg");
  }
});

test.afterAll(async () => {
  for (const album of albums) await apiDeleteEvent(cookie, album.id);
});

const photos = (page: Page) => page.getByRole("button", { name: /^Open photo/ });

test("two album pages and a Preview all load and follow a new photo and its ZIPs", async ({
  context,
}) => {
  test.setTimeout(60_000);
  const [first, second] = albums;
  const pages: Page[] = [];
  for (const path of [first.id, second.id, `${first.id}/preview`]) {
    const page = await context.newPage();
    await page.goto(`${WEB}/admin/events/${path}`);
    await expect(photos(page)).toHaveCount(1);
    pages.push(page);
  }
  const [albumPage, otherAlbumPage, preview] = pages;
  const ready = (page: Page, quality: string) =>
    page.getByTestId(`download-panel-${quality}`).getByText("Ready", { exact: true });
  for (const page of [albumPage, otherAlbumPage]) {
    await expect(ready(page, "DISPLAY")).toBeVisible({ timeout: 15_000 });
    await expect(ready(page, "ORIGINAL")).toBeVisible({ timeout: 15_000 });
  }

  await apiAddPhoto(cookie, first.id, "tests/fixtures/media/exif-6.jpg");

  await expect(photos(albumPage)).toHaveCount(2);
  await expect(photos(preview)).toHaveCount(2);
  for (const quality of ["DISPLAY", "ORIGINAL"]) {
    await expect(
      albumPage.getByTestId(`download-panel-${quality}`).getByText("2 / 2", { exact: true }),
    ).toBeVisible({ timeout: 15_000 });
  }
});

test("the ZIP page opened from Preview leads back to Preview", async ({ page }) => {
  const preview = `${WEB}/admin/events/${albums[1].id}/preview`;
  await page.goto(preview);
  await page.getByRole("button", { name: /^Download all/ }).click({ timeout: 15_000 });
  const back = page.getByRole("button", { name: "Back to preview" });
  await expect(back).toBeVisible();
  // A reload, such as one after signing in again, must not lose the way back.
  await page.reload();
  await back.click();

  await expect(page).toHaveURL(preview);
  await expect(photos(page)).toHaveCount(1);
});
