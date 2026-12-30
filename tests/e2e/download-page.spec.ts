/**
 * E2E tests for the gallery download page (/gallery/[slug]/download).
 *
 * Covers:
 *  - Unauthenticated access → redirected to password gate
 *  - An album without a ZIP says so and offers the way back
 *  - A ready part downloads and its marker persists in localStorage
 *  - Variant toggle: Kompakt is the default tab, Original is an explicit opt-in
 *
 * Every test gets its own album, so it passes alone, in any order and after
 * Playwright replaces the worker of a failed test.
 */
import { test as base, expect, type Page } from "@playwright/test";
import { authedFetch, uploadAndProcessPhoto, type TestEvent } from "../api/helpers.js";
import { WEB, apiSignIn, apiCreateEvent, apiDeleteEvent, uniqueSlug } from "./helpers.js";

const password = "dl-e2e-pass";

const test = base.extend<{ album: TestEvent; archivedAlbum: TestEvent }>({
  album: async ({ browserName }, use) => {
    const cookie = await apiSignIn();
    const name = "Download Page E2E Event";
    const { id, slug } = await apiCreateEvent(cookie, {
      name,
      slug: uniqueSlug(`dl-${browserName}`),
      password,
    });
    try {
      await use({ id, slug, name });
    } finally {
      await apiDeleteEvent(cookie, id);
    }
  },

  // One worker builds every album's ZIPs in turn, so setup can wait for its queue. A separate
  // limit, above the two waits' 90 and 60 seconds, keeps that wait out of the test's own.
  archivedAlbum: [
    async ({ album }, use) => {
      const cookie = await apiSignIn();
      await uploadAndProcessPhoto(cookie, album);
      const archiveAPI = `/api/events/${album.id}/download`;
      const qualities = ["DISPLAY", "ORIGINAL"];
      const builds = await Promise.all(
        qualities.map((quality) =>
          authedFetch(`${archiveAPI}/build-now?quality=${quality}`, cookie, { method: "POST" }),
        ),
      );
      expect(builds.map(({ ok }) => ok)).toEqual([true, true]);
      await expect
        .poll(
          async () =>
            Promise.all(
              qualities.map(async (quality) => {
                const status = await authedFetch(`${archiveAPI}/status?quality=${quality}`, cookie);
                return (await status.json()).status;
              }),
            ),
          { timeout: 60_000 },
        )
        .toEqual(["READY", "READY"]);
      await use(album);
    },
    { timeout: 180_000 },
  ],
});

// Guests carry no owner session.
test.use({ storageState: { cookies: [], origins: [] } });

async function openDownloadPage(page: Page, slug: string) {
  const unlock = await page.request.post(`${WEB}/api/gallery/${slug}/unlock`, {
    data: { password },
  });
  expect(unlock.ok()).toBe(true);
  await page.goto(`${WEB}/gallery/${slug}/download`);
}

test.describe("Gallery download page", () => {
  // ── Auth guard ─────────────────────────────────────────────────────────────

  test.describe("Given a guest with no gallery session", () => {
    test.describe("When they navigate directly to /gallery/:slug/download", () => {
      test("Then they are redirected to the password gate", async ({ page, album }) => {
        await page.goto(`${WEB}/gallery/${album.slug}/download`);

        await expect(page).toHaveURL(`${WEB}/gallery/${album.slug}`, { timeout: 10_000 });
        await expect(page.getByRole("button", { name: /unlock/i })).toBeVisible({
          timeout: 8_000,
        });
      });
    });
  });

  // ── Authenticated access — no archive yet ─────────────────────────────────

  test.describe("Given a guest with a valid gallery session and no archive ready", () => {
    test.describe("When they navigate to the download page", () => {
      test("Then they see an appropriate 'no archive' message and a back link", async ({
        page,
        album,
      }) => {
        await openDownloadPage(page, album.slug);

        // The page moves from the first message to the second once the empty build settles.
        await expect(
          page
            .getByText("This download is being prepared, please check back soon.")
            .or(page.getByText("No download available for this option yet.")),
        ).toBeVisible({ timeout: 8_000 });
        await expect(page.locator("a[download]")).toHaveCount(0);
        await expect(page.getByRole("button", { name: /back to gallery/i })).toBeVisible();
      });
    });
  });

  test("a populated archive exposes a part and persists its marker after reload", async ({
    page,
    archivedAlbum: { slug },
  }) => {
    await openDownloadPage(page, slug);
    await expect(page.getByRole("heading", { name: /download/i })).toBeVisible();

    const part = page.locator("a[download]").first();
    await expect(part).toBeVisible();
    const download = page.waitForEvent("download");
    await part.click();
    expect((await download).suggestedFilename()).toMatch(/\.zip$/);
    const marked = async () =>
      page.evaluate(
        (eventSlug) =>
          Object.keys(localStorage).some(
            (key) =>
              key.startsWith(`pixshar_dl_${eventSlug}_DISPLAY_part_1_`) &&
              localStorage.getItem(key) === "1",
          ),
        slug,
      );
    await expect.poll(marked).toBe(true);
    await page.reload();
    await expect(part.getByText("Downloaded")).toBeVisible();
    await expect.poll(marked).toBe(true);
  });

  // ── Variant toggle (Kompakt / Original) ───────────────────────────────────

  test.describe("Given a guest on the download page", () => {
    test.describe("When the page loads", () => {
      test("Then it defaults to the Kompakt tab (Kompakt is selected, Original is not)", async ({
        page,
        album,
      }) => {
        await openDownloadPage(page, album.slug);

        const kompakt = page.getByTestId("variant-toggle-kompakt");
        const original = page.getByTestId("variant-toggle-original");

        await expect(kompakt).toBeVisible({ timeout: 8_000 });
        await expect(original).toBeVisible();

        // Kompakt is the active tab on load; Original is never auto-selected.
        await expect(kompakt).toHaveAttribute("aria-selected", "true");
        await expect(original).toHaveAttribute("aria-selected", "false");
      });
    });

    test.describe("When the guest explicitly clicks the Original tab", () => {
      test("Then Original becomes selected and its content is shown", async ({
        page,
        archivedAlbum,
      }) => {
        await openDownloadPage(page, archivedAlbum.slug);

        const kompakt = page.getByTestId("variant-toggle-kompakt");
        const original = page.getByTestId("variant-toggle-original");
        await expect(kompakt).toHaveAttribute("aria-selected", "true", {
          timeout: 8_000,
        });

        // Switching to Original must be an explicit user action.
        await original.click();
        await expect(original).toHaveAttribute("aria-selected", "true");
        await expect(kompakt).toHaveAttribute("aria-selected", "false");

        await expect(page.getByRole("link", { name: /download gallery/i })).toBeVisible();
      });
    });

    test.describe("When only the Kompakt variant is mid-build", () => {
      test("Then the building banner shows on the Kompakt tab and not on Original", async ({
        page,
        album,
      }) => {
        // A guest's first visit to an album starts its Kompakt build. Without live
        // updates the page keeps that first reading however fast the build ends.
        await page.route("**/download/stream", (route) => route.abort());
        await openDownloadPage(page, album.slug);

        const banner = page.getByTestId("building-banner");
        await expect(banner).toBeVisible({ timeout: 8_000 });
        await page.getByTestId("variant-toggle-original").click();
        await expect(banner).toBeHidden();
      });
    });
  });
});
