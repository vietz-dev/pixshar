import { expect, test, type Page } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

// Intent: an owner deleted photos they could not see, because ticks made under one photographer
// stayed in the bulk actions after the filter moved to another.

test.describe("Given an owner who ticks a photo by Anna and then one by Ben", () => {
  let cookie: string;
  let albumId: string;

  test.beforeEach(async ({ page }) => {
    test.setTimeout(90_000);
    cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("photo-selection"),
      password: "gallery-pass-123",
    });
    albumId = album.id;
    await uploadAs(page, "Anna", "tests/fixtures/media/parity.jpg");
    await uploadAs(page, "Ben", "tests/fixtures/media/exif-6.jpg");

    await page.getByRole("button", { name: "Select", exact: true }).click();
    await filterBy(page, "Anna");
    await page.getByRole("button", { name: "Select photo by Anna" }).click();
    await filterBy(page, "Ben");
    await page.getByRole("button", { name: "Select photo by Ben" }).click();
  });

  test.afterEach(async () => {
    await apiDeleteEvent(cookie, albumId);
  });

  test("Then Delete removes only the photo on screen", async ({ page }) => {
    await expect.soft(page.getByText("1 selected", { exact: true })).toBeVisible();

    await filterBy(page, "All");
    await expect(page.getByText("2 selected", { exact: true })).toBeVisible();
    await filterBy(page, "Ben");

    await page.getByRole("button", { name: /^Delete \(/ }).click();
    await page
      .getByRole("alertdialog")
      .getByRole("button", { name: /^Delete/ })
      .click();
    await expect(page.getByText(/photos? deleted$/)).toBeVisible();
    expect(await photographers(page)).toEqual(["Anna"]);
  });

  test("Then Set photographer renames only the photo on screen", async ({ page }) => {
    await page.getByRole("button", { name: "Set photographer", exact: true }).click();
    const dialog = page.getByRole("dialog", { name: "Set photographer name" });
    await dialog.getByRole("textbox").fill("Clara");
    await dialog.getByRole("button", { name: "Apply" }).click();
    await expect(page.getByText(/photos? updated$/)).toBeVisible();
    await expect(page.getByRole("button", { name: /^Anna/ })).toBeVisible();
    expect(await photographers(page)).toEqual(["Anna", "Clara"]);
  });

  async function uploadAs(page: Page, name: string, file: string) {
    await page.goto(`${WEB}/admin/events/${albumId}`);
    await page.getByPlaceholder("Your name or leave blank").fill(name);
    await page.locator("input[type=file]").setInputFiles(file);
    await expect
      .poll(async () => (await photographers(page)).includes(name), { timeout: 30_000 })
      .toBe(true);
    await page.reload();
  }

  async function filterBy(page: Page, name: string) {
    await page.getByRole("button", { name: new RegExp(`^${name}\\s*\\d+$`) }).click();
  }

  async function photographers(page: Page) {
    const response = await page.request.get(`${WEB}/api/events/${albumId}`);
    const { photos } = (await response.json()) as {
      photos: { photographerName: string; status: string }[];
    };
    return photos
      .filter(({ status }) => status === "PROCESSED")
      .map(({ photographerName }) => photographerName)
      .toSorted();
  }
});
