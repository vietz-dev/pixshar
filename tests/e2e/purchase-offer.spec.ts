import { test, expect } from "@playwright/test";
import { WEB, apiCreateEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe("Approved test purchase recovery", () => {
  test.use({ locale: "de-DE" });
  test.skip(
    process.env.PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED !== "true",
    "Requires an isolated test-only checkout fixture",
  );
  test("chooses server terms with the keyboard and recovers the pending purchase after reload", async ({
    page,
  }) => {
    const cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, {
      name: "Hochzeitsalbum",
      slug: uniqueSlug("wedding-offer"),
      password: "guest-password",
    });
    try {
      await page.goto(`${WEB}/admin/events/${album.id}`);
      const choice = page.getByRole("radio", { name: /25 GB für 90 Tage/ });
      await expect(choice).toBeVisible();
      await choice.focus();
      await page.keyboard.press("Space");
      await expect(choice).toBeChecked();
      await page.getByRole("button", { name: "Auswahl bestätigen" }).click();
      await expect(page.getByRole("button", { name: "Weiter zur Zahlung" })).toBeVisible();
      const terms = await page.request.get(`${WEB}/api/events/${album.id}/entitlement`);
      expect(await terms.json()).toMatchObject({
        offerId: "25gb-90d",
        grossCents: 4400,
        originalBytes: 25000000000,
        termDays: 90,
        paidAt: null,
      });
      await page.reload();
      await expect(page.getByRole("button", { name: "Weiter zur Zahlung" })).toBeVisible();
      await expect(page.getByRole("radio", { name: /25 GB/ })).toHaveCount(0);
    } finally {
      await page.request.delete(`${WEB}/api/events/${album.id}`);
    }
  });
});
