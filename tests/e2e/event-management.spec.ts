import { test, expect } from "@playwright/test";
import {
  WEB,
  loginAsAdmin,
  apiSignIn,
  apiCreateEvent,
  apiDeleteEvent,
  uniqueSlug,
} from "./helpers.js";

test.describe("Event management", () => {
  // Single shared admin cookie — only one sign-in per file to avoid rate limits.
  let adminCookie: string;

  test.beforeAll(async () => {
    adminCookie = await apiSignIn();
  });

  // ─── Create event ─────────────────────────────────────────────────────────

  test.describe("Given an authenticated admin on the dashboard", () => {
    test.describe("When they click New Event and fill in valid details", () => {
      let eventId: string | null = null;
      const slug = uniqueSlug("new-evt");

      test.afterAll(async () => {
        if (eventId) await apiDeleteEvent(adminCookie, eventId);
      });

      test("Then the event is created and they land on the event detail page", async ({ page }) => {
        await loginAsAdmin(page);
        await page.getByRole("button", { name: /new event/i }).click();
        await expect(page).toHaveURL(/\/admin\/events\/new/, { timeout: 8_000 });

        // Fill in the form using placeholder selectors (labels are not associated via for/id)
        await page.getByPlaceholder("e.g. Marlowe & June").fill("E2E Test Event");
        await page.getByPlaceholder("slug").fill(slug);
        await page.getByPlaceholder("Guests enter this to unlock").fill("e2e-pass-123");

        await page.getByRole("button", { name: /create/i }).click();

        await expect(page).toHaveURL(/\/admin\/events\/[^/]+$/, { timeout: 12_000 });
        await expect(page).not.toHaveURL(/\/admin\/events\/new/);

        const url = page.url();
        const match = url.match(/\/admin\/events\/([^/?#]+)$/);
        if (match) eventId = match[1];

        await expect(page.getByRole("heading", { name: "E2E Test Event" })).toBeVisible();
      });
    });
  });

  // ─── Admin dashboard shows events ─────────────────────────────────────────

  test.describe("Given the admin has an existing event", () => {
    test.describe("When they visit the admin dashboard", () => {
      let eventId: string;

      test.beforeAll(async () => {
        const ev = await apiCreateEvent(adminCookie, {
          name: "Dashboard Test Event",
          slug: uniqueSlug("dash"),
          password: "pass",
        });
        eventId = ev.id;
      });

      test.afterAll(async () => {
        await apiDeleteEvent(adminCookie, eventId);
      });

      test("Then the event appears on the dashboard with its name and photo count", async ({
        page,
      }) => {
        await loginAsAdmin(page);
        await expect(page.getByText("Dashboard Test Event")).toBeVisible({ timeout: 10_000 });
        await expect(page.getByText(/photos/i).first()).toBeVisible();
      });
    });
  });

  // ─── Event detail page ────────────────────────────────────────────────────

  test.describe("Given an existing event", () => {
    test.describe("When the admin opens the event detail page", () => {
      let eventId: string;
      const slug = uniqueSlug("detail");

      test.beforeAll(async () => {
        const ev = await apiCreateEvent(adminCookie, {
          name: "Detail View Event",
          slug,
          password: "pass",
          description: "Photos from the garden party",
        });
        eventId = ev.id;
      });

      test.afterAll(async () => {
        await apiDeleteEvent(adminCookie, eventId);
      });

      test("Then they see the event info, share link, and an upload zone", async ({ page }) => {
        await loginAsAdmin(page);
        await page.goto(`${WEB}/admin/events/${eventId}`);

        await expect(page.getByRole("heading", { name: "Detail View Event" })).toBeVisible({
          timeout: 8_000,
        });
        const shareSection = page.getByText("Share this gallery", { exact: true }).locator("..");
        await expect(
          shareSection.getByText(`${WEB}/gallery/${slug}`, { exact: true }),
        ).toBeVisible();
        await expect(page.getByText(/upload|drag/i).first()).toBeVisible();
      });

      // Intent: an owner can correct an album's name and description after creating it.
      test("Then they can change the name and description guests read", async ({
        page,
        browser,
      }) => {
        await page.goto(`${WEB}/admin/events/${eventId}`);
        await page.getByRole("button", { name: "Edit details" }).click();
        const dialog = page.getByRole("dialog", { name: "Edit details" });
        const name = dialog.getByLabel("Event name");
        const description = dialog.getByLabel("Description");
        await expect(name).toHaveValue("Detail View Event");
        await expect(description).toHaveValue("Photos from the garden party");

        await name.fill("Hannah and Jonas");
        await description.fill("Photos from our wedding");
        await dialog.getByRole("button", { name: "Save" }).click();
        await expect(dialog).toBeHidden();
        await expect(page.getByRole("heading", { name: "Hannah and Jonas" })).toBeVisible();

        const guest = await browser.newContext({ storageState: { cookies: [], origins: [] } });
        try {
          const cover = await guest.newPage();
          await cover.goto(`${WEB}/gallery/${slug}`);
          await expect(cover.getByRole("heading", { name: "Hannah and Jonas" })).toBeVisible();
          await expect(cover.getByText("Photos from our wedding")).toBeVisible();
        } finally {
          await guest.close();
        }
      });

      // Intent: an owner learns what a new share link breaks before saving it.
      test("Then editing the share link warns that the old link and printed QR code stop working", async ({
        page,
      }) => {
        await page.goto(`${WEB}/admin/events/${eventId}`);
        const warning = page.getByText(/old link and any printed QR code stop working/);
        await expect(page.getByRole("button", { name: "Edit share link" })).toBeVisible();
        await expect(warning).toHaveCount(0);

        await page.getByRole("button", { name: "Edit share link" }).click();
        await expect(warning).toBeVisible();
      });
    });
  });

  // ─── Delete event ─────────────────────────────────────────────────────────

  test.describe("Given an existing event on the admin event detail page", () => {
    test.describe("When the admin clicks Delete and confirms the browser dialog", () => {
      let eventId: string;
      const eventName = "Event To Delete";

      test.beforeAll(async () => {
        const ev = await apiCreateEvent(adminCookie, {
          name: eventName,
          slug: uniqueSlug("del"),
          password: "pass",
        });
        eventId = ev.id;
      });

      test("Then the event is removed and they are redirected to the dashboard", async ({
        page,
      }) => {
        await loginAsAdmin(page);
        await page.goto(`${WEB}/admin/events/${eventId}`);
        await expect(page.getByRole("heading", { name: eventName })).toBeVisible({
          timeout: 8_000,
        });

        // confirm() dialog is triggered by the Delete button — accept before it opens.
        page.on("dialog", (dialog) => dialog.accept());
        await page.getByRole("button", { name: /^delete$/i }).click();

        // Should redirect back to the admin dashboard (exact /admin, not /admin/events/...)
        await expect(page).toHaveURL(/\/admin$/, { timeout: 10_000 });
        await expect(page.getByText(eventName)).not.toBeVisible({ timeout: 6_000 });
      });
    });
  });
});
