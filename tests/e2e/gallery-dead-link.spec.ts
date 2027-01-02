/**
 * Intent: a guest whose gallery link is mistyped or was replaced learns at once that it leads nowhere,
 * instead of being asked for a password that can never work.
 */
import { expect, test, type Page } from "@playwright/test";
import { authedFetch } from "../api/helpers.js";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const password = "silver-wedding-25";
let cookie: string;
let album: { id: string; slug: string };

// Guests carry no owner session.
test.use({ storageState: { cookies: [], origins: [] } });

test.beforeEach(async () => {
  cookie = await apiSignIn();
  album = await apiCreateEvent(cookie, {
    name: "Silver wedding",
    slug: uniqueSlug("silver-wedding"),
    password,
  });
});

test.afterEach(async () => {
  await apiDeleteEvent(cookie, album.id);
});

async function changeLink(): Promise<string> {
  const slug = `${album.slug}-2027`;
  const changed = await authedFetch(`/api/events/${album.id}`, cookie, {
    method: "PATCH",
    body: JSON.stringify({ slug }),
  });
  expect(changed.status).toBe(200);
  return slug;
}

async function expectDeadLink(page: Page) {
  await expect(page.getByRole("heading", { name: "No gallery at this link" })).toBeVisible({
    timeout: 10_000,
  });
  await expect(page.getByLabel("Enter password")).toHaveCount(0);
}

test("a mistyped link says there is no gallery instead of asking for the password", async ({
  page,
}) => {
  await page.goto(`${WEB}/gallery/${album.slug}-typo`);

  await expectDeadLink(page);
});

test("a guest inside the gallery learns that its link was changed", async ({ page }) => {
  const unlock = await page.request.post(`${WEB}/api/gallery/${album.slug}/unlock`, {
    data: { password },
  });
  expect(unlock.status()).toBe(200);
  await page.goto(`${WEB}/gallery/${album.slug}/view`);
  await expect(page.getByRole("button", { name: "Upload your photos" })).toBeVisible();
  const slug = await changeLink();

  await expectDeadLink(page);
  // The toast leaves by itself after five seconds; until then it would ask for a password there is no field for.
  await expect(page.getByText("Please enter the gallery password again.")).toBeHidden({
    timeout: 2_000,
  });
  await page.goto(`${WEB}/gallery/${slug}`);
  await expect(page.getByLabel("Enter password")).toBeVisible();
});

test("the password form gives way when the link was changed while it was open", async ({
  page,
}) => {
  await page.goto(`${WEB}/gallery/${album.slug}`);
  await page.getByLabel("Enter password").fill(password);
  await changeLink();
  await page.getByRole("button", { name: "Unlock gallery" }).click();

  await expectDeadLink(page);
});
