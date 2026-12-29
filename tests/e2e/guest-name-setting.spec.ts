import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test("Owner choice controls whether an account-free guest must enter a name", async ({
  page,
  browser,
}) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("guest-name"),
    password: "gallery-pass-123",
  });
  const guest = await browser.newContext({
    viewport: { width: 390, height: 844 },
  });
  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    const setting = page.getByRole("checkbox", {
      name: "Require guests to enter their name",
    });
    await expect(setting).not.toBeChecked();
    await page.getByText("Require guests to enter their name").click();
    await expect(setting).toBeChecked();
    await expect(page.getByText("Guest name setting saved")).toBeVisible();
    await page.reload();
    await expect(setting).toBeChecked();

    const guestPage = await guest.newPage();
    await guestPage.goto(`${WEB}/gallery/${event.slug}`);
    await guestPage.locator('input[type="password"]').fill("gallery-pass-123");
    await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    const submit = guestPage.getByRole("button", { name: "Upload 1 photo" });
    await expect(submit).toBeDisabled();
    await guestPage.getByLabel("Your name (required)").fill("   ");
    await expect(submit).toBeDisabled();
    await guestPage.getByLabel("Your name (required)").fill("Alex");
    await expect(submit).toBeEnabled();
    await submit.click();
    await expect(guestPage.getByRole("button", { name: "Close", exact: true })).toBeVisible();

    await page.getByText("Require guests to enter their name").click();
    await expect(setting).not.toBeChecked();
    await expect(page.getByText("Guest name setting saved")).toBeVisible();
    await page.reload();
    await expect(setting).not.toBeChecked();
    await guestPage.reload();
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.png");
    await expect(guestPage.getByLabel("Your name (optional)")).toBeVisible();
    await expect(guestPage.getByRole("button", { name: "Upload 1 photo" })).toBeEnabled();
    await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
    await expect(guestPage.getByRole("button", { name: "Close", exact: true })).toBeVisible();
  } finally {
    await guest.close();
    await apiDeleteEvent(cookie, event.id);
  }
});
