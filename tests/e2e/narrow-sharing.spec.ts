import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe("Narrow album sharing", () => {
  let cookie: string;
  let event: { id: string; slug: string };

  test.beforeAll(async () => {
    cookie = await apiSignIn();
    event = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("narrow-sharing"),
      password: "gallery-pass-123",
    });
  });

  test.afterAll(async () => {
    await apiDeleteEvent(cookie, event.id);
  });

  test("The share destination is readable while the slug stays editable", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 568 });
    await page.goto(`${WEB}/admin/events/new`);
    const prefix = page.getByText(`${new URL(WEB).host}/gallery/`, { exact: true });
    await expect(prefix).toBeVisible();
    const bounds = await prefix.evaluate((element) => ({
      client: element.clientWidth,
      scroll: element.scrollWidth,
    }));
    expect(bounds.scroll).toBeLessThanOrEqual(bounds.client);
    await page.getByPlaceholder("slug").fill("hannah-and-jonas");
    await expect(page.getByPlaceholder("slug")).toHaveValue("hannah-and-jonas");
  });

  test("The QR dialog initially keeps all actions in the viewport", async ({ page }) => {
    await page.setViewportSize({ width: 320, height: 568 });
    await page.goto(`${WEB}/admin/events/${event.id}`);
    await page.getByRole("button", { name: "Printable QR" }).click();
    const dialog = page.getByRole("dialog");
    await expect(dialog.getByRole("img", { name: "Printable gallery QR" })).toBeVisible();
    for (const name of ["Close", "Download PNG", "Print QR"]) {
      const button = dialog.getByRole(name === "Download PNG" ? "link" : "button", { name });
      await expect(button).toBeVisible();
      const rect = await button.boundingBox();
      expect(rect).not.toBeNull();
      expect(rect!.x).toBeGreaterThanOrEqual(0);
      expect(rect!.x + rect!.width).toBeLessThanOrEqual(320);
      expect(rect!.y).toBeGreaterThanOrEqual(0);
      expect(rect!.y + rect!.height).toBeLessThanOrEqual(568);
    }
  });

  test("Guests can read the optional attribution explanation on a narrow screen", async ({
    page,
  }) => {
    await page.setViewportSize({ width: 320, height: 568 });
    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${event.slug}`);
    await page.locator("input[type=password]").fill("gallery-pass-123");
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await page.getByRole("button", { name: "Upload your photos" }).click();
    const hint = page.getByText("Optional — so guests know whose photos these are", {
      exact: true,
    });
    await expect(hint).toBeVisible();
    const bounds = await hint.evaluate((element) => ({
      client: element.clientWidth,
      scroll: element.scrollWidth,
    }));
    expect(bounds.scroll).toBeLessThanOrEqual(bounds.client);
  });
});
