import { execFileSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { test, expect } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe("Approved payment holds preserve album exports", () => {
  test.use({ locale: "en-US", timezoneId: "UTC" });
  test.skip(
    process.env.PIXSHAR_HOSTED_MODE !== "true" ||
      process.env.PIXSHAR_PAID_ALBUMS_ENABLED !== "true",
    "Requires the disposable hosted paid-album fixture",
  );

  let cookie: string;
  let eventId: string;
  let purchaseId: string;
  let slug: string;

  function sql(statement: string) {
    const project = process.env.PIXSHAR_CI_PROJECT;
    if (!project || !/^[a-z0-9_-]+$/.test(project) || !/^[a-z0-9]+$/.test(eventId)) {
      throw new Error("A disposable Compose project and album are required");
    }
    execFileSync("docker", [
      "compose",
      "-p",
      project,
      "-f",
      "tests/ci-compose.yml",
      "exec",
      "-T",
      "postgres",
      "psql",
      "-U",
      "pixshar",
      "-d",
      "pixshar_app_check",
      "-X",
      "-q",
      "-v",
      "ON_ERROR_STOP=1",
      "-c",
      statement,
    ]);
  }

  test.beforeEach(async () => {
    cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, {
      name: "Garden wedding payment hold",
      slug: uniqueSlug("payment-hold"),
      password: "wedding-guest",
    });
    eventId = album.id;
    slug = album.slug;
    const response = await fetch(`${API}/api/events/${eventId}/purchase`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Cookie: cookie },
      body: JSON.stringify({ offerId: "5gb-90d", version: 1 }),
    });
    expect(response.status).toBe(201);
    purchaseId = ((await response.json()) as { id: string }).id;
    if (!/^[a-z0-9]+$/.test(purchaseId)) throw new Error("Invalid purchase fixture");
    // The schema counts a term in 24-hour days; interval '90 days' would follow the database's clock changes.
    sql(`UPDATE pixshar_album_purchase SET paid_at=now(),expires_at=now()+term_days*interval '24 hours',
      inventory_next_at=now()+interval '1 day' WHERE id='${purchaseId}'`);
  });

  test.afterEach(async () => {
    if (!eventId) return;
    const response = await fetch(`${API}/api/events/${eventId}`, {
      method: "DELETE",
      headers: { Cookie: cookie },
    });
    expect([200, 404]).toContain(response.status);
    sql(`DELETE FROM pixshar_album_purchase WHERE deleted_album_prefix='${eventId}/'`);
  });

  test("explains paused uploads and keeps the original photo downloadable", async ({
    page,
  }, testInfo) => {
    test.setTimeout(90_000);
    await page.goto(`${WEB}/admin/events/${eventId}`);
    const completed = page.waitForResponse((response) =>
      response.url().endsWith(`/api/upload/events/${eventId}/photos/complete`),
    );
    await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    expect((await completed).status()).toBe(202);
    await expect
      .poll(
        async () => {
          const response = await fetch(`${API}/api/upload/events/${eventId}/photos/status`, {
            headers: { Cookie: cookie },
          });
          return (await response.json()) as { pending: number; processed: number; failed: number };
        },
        { timeout: 45_000 },
      )
      .toMatchObject({ pending: 0, processed: 1, failed: 0 });

    // Checkout review: stage one more photo before the hold so the server refuses completion, not the PUT.
    const completionPath = `/api/upload/events/${eventId}/photos/complete`;
    await page.route(
      `**${completionPath}`,
      async (route) => {
        sql(
          `UPDATE pixshar_album_purchase SET payment_hold_reason='refunded' WHERE id='${purchaseId}'`,
        );
        await route.continue();
      },
      { times: 1 },
    );
    const refused = page.waitForResponse((response) => response.url().endsWith(completionPath));
    await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.png");
    expect((await refused).status()).toBe(403);
    await expect(page.getByText("1 uploaded · 1 failed", { exact: true })).toBeVisible();

    const checkOwner = async (viewport: { width: number; height: number }) => {
      await page.setViewportSize(viewport);
      await page.goto(`${WEB}/admin/events/${eventId}`);
      await expect(
        page.getByText(
          "Uploads are paused because of a payment issue. Existing photos and downloads remain available until hosting ends.",
        ),
      ).toBeVisible();
      await expect(page.getByText("browse", { exact: true })).toBeHidden();
      await expect(page.getByRole("link", { name: "Contact support" })).toHaveCount(0);
      await expect(page.getByText(/contact support/i)).toHaveCount(0);
      await expect(
        page.getByRole("heading", { name: "Download archive", exact: true }),
      ).toBeVisible();
    };
    await checkOwner({ width: 1280, height: 800 });
    await checkOwner({ width: 375, height: 812 });

    const build = await fetch(`${API}/api/events/${eventId}/download/build-now?quality=ORIGINAL`, {
      method: "POST",
      headers: { Cookie: cookie },
    });
    expect(build.ok).toBeTruthy();
    await expect
      .poll(
        async () => {
          const response = await fetch(
            `${API}/api/events/${eventId}/download/status?quality=ORIGINAL`,
            { headers: { Cookie: cookie } },
          );
          return ((await response.json()) as { status: string }).status;
        },
        { timeout: 30_000 },
      )
      .toBe("READY");

    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${slug}`);
    await page.getByRole("textbox", { name: "Enter password" }).fill("wedding-guest");
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await expect(page).toHaveURL(new RegExp(`/gallery/${slug}/view$`));
    const checkGuest = async (viewport: { width: number; height: number }) => {
      await page.setViewportSize(viewport);
      await page.goto(`${WEB}/gallery/${slug}/view`);
      await page.getByRole("button", { name: "Upload your photos" }).click();
      await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.png");
      const denied = page.waitForResponse((response) =>
        response.url().endsWith(`/api/gallery/${slug}/upload/init`),
      );
      await page.getByRole("button", { name: "Upload 1 photo" }).click();
      const response = await denied;
      expect(response.status()).toBe(403);
      expect(await response.json()).toMatchObject({ code: "ALBUM_PAYMENT_HOLD" });
      await expect(
        page.getByText("Uploads are paused for this album. Please contact the album owner."),
      ).toBeVisible();
    };
    await checkGuest({ width: 1280, height: 800 });
    await checkGuest({ width: 375, height: 812 });
    await page.goto(`${WEB}/gallery/${slug}/download`);
    await page.getByTestId("variant-toggle-original").click();
    const part = page.locator("a[download]").first();
    await expect(part).toBeVisible();
    const download = page.waitForEvent("download");
    await part.click();
    const archive = await download;
    expect(archive.suggestedFilename()).toMatch(/\.zip$/);
    const archivePath = testInfo.outputPath("held-originals.zip");
    await archive.saveAs(archivePath);
    const exported = execFileSync("python3", [
      "-c",
      `import sys, zipfile
with zipfile.ZipFile(sys.argv[1]) as archive:
    names = [name for name in archive.namelist() if name.lower().endswith('.jpg')]
    assert len(names) == 1
    sys.stdout.buffer.write(archive.read(names[0]))`,
      archivePath,
    ]);
    expect(exported.equals(readFileSync("tests/fixtures/media/parity.jpg"))).toBe(true);
  });

  test("reports a guest completion refused by a newly applied payment hold", async ({ page }) => {
    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${slug}`);
    await page.getByRole("textbox", { name: "Enter password" }).fill("wedding-guest");
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await page.getByRole("button", { name: "Upload your photos" }).click();
    const completionPath = `/api/gallery/${slug}/upload/complete`;
    await page.route(
      `**${completionPath}`,
      async (route) => {
        sql(
          `UPDATE pixshar_album_purchase SET payment_hold_reason='disputed' WHERE id='${purchaseId}'`,
        );
        const response = await route.fetch();
        expect(response.status()).toBe(403);
        expect(await response.json()).toMatchObject({ code: "ALBUM_PAYMENT_HOLD" });
        await route.fulfill({ response });
      },
      { times: 1 },
    );
    const refused = page.waitForResponse((response) => response.url().endsWith(completionPath));
    await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.png");
    await page.getByRole("button", { name: "Upload 1 photo" }).click();
    expect((await refused).status()).toBe(403);
    await expect(page.getByText("0 uploaded · 1 failed", { exact: true })).toBeVisible();
    await expect(
      page.getByText("Uploads are paused for this album. Please contact the album owner."),
    ).toBeVisible();
  });
});
