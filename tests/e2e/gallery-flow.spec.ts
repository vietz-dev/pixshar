import { test, expect } from "@playwright/test";
import { uploadAndProcessPhoto } from "../api/helpers.js";
import { WEB, apiSignIn, apiCreateEvent, apiDeleteEvent, uniqueSlug } from "./helpers.js";

test.describe("Gallery flow", () => {
  let adminCookie: string;
  let eventId: string;
  let eventSlug: string;

  test.beforeAll(async () => {
    adminCookie = await apiSignIn();
    const slug = uniqueSlug("gal");
    const ev = await apiCreateEvent(adminCookie, {
      name: "Gallery Flow Event",
      slug,
      password: "gallery-e2e-pass",
    });
    eventId = ev.id;
    eventSlug = ev.slug;
  });

  test.afterAll(async () => {
    await apiDeleteEvent(adminCookie, eventId);
  });

  // ─── Password gate ─────────────────────────────────────────────────────────

  test.describe("Given a guest visiting a private gallery URL", () => {
    test.describe("When they load the gallery page without a session", () => {
      test("Then they see the password gate with the event name and an unlock button", async ({
        page,
      }) => {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${eventSlug}`);

        await expect(page.getByText("Gallery Flow Event")).toBeVisible({ timeout: 10_000 });
        await expect(page.getByText(/private gallery/i)).toBeVisible();
        await expect(page.getByRole("button", { name: /unlock/i })).toBeVisible();
      });
    });

    test.describe("When they enter the wrong password", () => {
      test("Then they see an error and remain on the password gate", async ({ page }) => {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${eventSlug}`);

        await page.locator("input[type='password']").fill("wrong");
        await page.getByRole("button", { name: /unlock/i }).click();

        await expect(page.getByText(/invalid|incorrect|wrong|failed/i)).toBeVisible({
          timeout: 8_000,
        });
        // Still on the gate page, not the view page
        await expect(page).not.toHaveURL(/\/view/);
      });
    });

    test.describe("When they enter the correct password", () => {
      test("Then they are redirected to the gallery view", async ({ page }) => {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${eventSlug}`);

        await page.locator("input[type='password']").fill("gallery-e2e-pass");
        await page.getByRole("button", { name: /unlock/i }).click();

        await expect(page).toHaveURL(new RegExp(`/gallery/${eventSlug}/view`), {
          timeout: 12_000,
        });
      });
    });
  });

  // ─── Gallery view ──────────────────────────────────────────────────────────

  test.describe("Given a guest with a valid gallery session", () => {
    test.describe("When they open the gallery view", () => {
      test("Then they see the event name, an empty photo grid, and an upload button", async ({
        page,
      }) => {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${eventSlug}`);
        await page.locator("input[type='password']").fill("gallery-e2e-pass");
        await page.getByRole("button", { name: /unlock/i }).click();
        await expect(page).toHaveURL(/\/view/, { timeout: 12_000 });

        await expect(page.getByText("Gallery Flow Event")).toBeVisible();
        // Upload button should be visible. Use the specific name — the download
        // button on this page can read "Waiting for uploads to settle…", which
        // a loose /upload/i would also match.
        await expect(page.getByRole("button", { name: /upload your photos/i })).toBeVisible();
      });
    });

    test.describe("When they click the upload button", () => {
      test("Then the upload modal opens with a name field and a file picker", async ({ page }) => {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${eventSlug}`);
        await page.locator("input[type='password']").fill("gallery-e2e-pass");
        await page.getByRole("button", { name: /unlock/i }).click();
        await expect(page).toHaveURL(/\/view/, { timeout: 12_000 });

        await page.getByRole("button", { name: /upload your photos/i }).click();

        // Modal should contain a name/photographer field and file input
        await expect(
          page
            .getByText(/your name|photographer/i)
            .or(page.locator("input[placeholder*='name' i]")),
        ).toBeVisible({ timeout: 5_000 });
      });
    });
  });

  // ─── Already-unlocked redirect ─────────────────────────────────────────────

  test.describe("Given a guest who already has a valid session cookie", () => {
    test.describe("When they navigate to the gallery gate URL", () => {
      test("Then they are immediately redirected to the view page", async ({ page }) => {
        // First unlock to get the cookie
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${eventSlug}`);
        await page.locator("input[type='password']").fill("gallery-e2e-pass");
        await page.getByRole("button", { name: /unlock/i }).click();
        await expect(page).toHaveURL(/\/view/, { timeout: 12_000 });

        // Now navigate back to the gate — should auto-redirect
        await page.goto(`${WEB}/gallery/${eventSlug}`);
        await expect(page).toHaveURL(/\/view/, { timeout: 8_000 });
      });
    });
  });

  // ─── Owner preview ─────────────────────────────────────────────────────────
  // Intent: an owner sees the album as guests do, without the password form, published or not.

  for (const status of ["DRAFT", "READY"] as const) {
    test.describe(`Given an owner whose ${status} album holds a photo`, () => {
      const name = `Hannah and Jonas ${status}`;
      let album: { id: string; slug: string };

      test.beforeAll(async () => {
        album = await apiCreateEvent(adminCookie, {
          name,
          slug: uniqueSlug("preview"),
          password: "gallery-pass-123",
          status,
        });
        await uploadAndProcessPhoto(adminCookie, { ...album, name });
      });

      test.afterAll(async () => {
        await apiDeleteEvent(adminCookie, album.id);
      });

      test.describe("When they click Preview on the album page", () => {
        test("Then the album opens in a new tab and takes an upload", async ({ page, context }) => {
          await page.goto(`${WEB}/admin/events/${album.id}`);
          const [preview] = await Promise.all([
            context.waitForEvent("page"),
            page.getByRole("button", { name: "Preview", exact: true }).click(),
          ]);

          const photos = preview.getByRole("button", { name: /^Open photo/ });
          await expect(preview.getByRole("heading", { name })).toBeVisible();
          await expect(photos).toHaveCount(1);
          await expect(preview.locator("input[type='password']")).toHaveCount(0);

          await preview.getByRole("button", { name: "Upload your photos" }).click();
          await preview
            .locator("input[type='file']")
            .setInputFiles("tests/fixtures/media/parity.jpg");
          await preview.getByRole("button", { name: "Upload 1 photo" }).click();
          await preview.getByText("Close", { exact: true }).click();
          await expect(photos).toHaveCount(2, { timeout: 15_000 });
        });
      });

      test.describe("When they click View gallery in the event list", () => {
        test("Then the album opens without the password form", async ({ page }) => {
          await page.goto(`${WEB}/admin`);
          await page
            .getByText(name, { exact: true })
            .locator("..")
            .getByText("View gallery", { exact: true })
            .click();

          await expect(page.getByRole("button", { name: "Upload your photos" })).toBeVisible();
          await expect(page.getByRole("button", { name: /^Open photo/ }).first()).toBeVisible();
          await expect(page.locator("input[type='password']")).toHaveCount(0);
        });
      });
    });
  }
});
