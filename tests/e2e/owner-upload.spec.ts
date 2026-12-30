import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test("uploads a photo the owner drops on 'Drop photos here'", async ({ page }) => {
  const cookie = await apiSignIn();
  const album = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("owner-drop"),
    password: "gallery-pass-123",
  });
  try {
    await page.goto(`${WEB}/admin/events/${album.id}`, { waitUntil: "commit" });
    await page.getByText(/Drop photos here/).drop({ files: "tests/fixtures/media/parity.jpg" });
    await expect(page.getByText("All 1 photos uploaded", { exact: true })).toBeVisible();
  } finally {
    await apiDeleteEvent(cookie, album.id);
  }
});
