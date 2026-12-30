import { execFileSync } from "node:child_process";
import { test, expect, type BrowserContext, type Page } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiSignIn, uniqueSlug } from "./helpers.js";

async function trackStreams(guestPage: Page) {
  await guestPage.addInitScript(() => {
    const streams = new Set<EventSource>();
    const NativeEventSource = window.EventSource;
    window.EventSource = class extends NativeEventSource {
      constructor(url: string | URL, configuration?: EventSourceInit) {
        super(url, configuration);
        streams.add(this);
      }
    };
    Object.assign(window, {
      closeTestStreams: () => {
        streams.forEach((stream) => stream.close());
        return streams.size;
      },
    });
  });
}
async function stopStreams(guestPage: Page) {
  return guestPage.evaluate(() => {
    return (window as Window & { closeTestStreams?: () => number }).closeTestStreams?.() ?? 0;
  });
}
async function closeGuest(context: BrowserContext, failed: boolean) {
  let timer: ReturnType<typeof setTimeout> | undefined;
  try {
    await Promise.race([
      (async () => {
        await Promise.all(context.pages().map(stopStreams));
        await context.close();
      })(),
      new Promise<never>((_, reject) => {
        timer = setTimeout(() => reject(new Error("Guest context cleanup timed out")), 5_000);
      }),
    ]);
  } catch (error) {
    if (!failed) throw error;
  } finally {
    clearTimeout(timer);
  }
}

test.describe("Approved album entitlement owner view", () => {
  test.use({ locale: "en-US", timezoneId: "UTC" });
  test.skip(
    process.env.PIXSHAR_HOSTED_MODE !== "true" ||
      process.env.PIXSHAR_PAID_ALBUMS_ENABLED !== "true",
    "Requires the disposable hosted paid-album fixture",
  );

  let cookie: string;
  let eventId: string;
  let slug: string;
  let purchaseId: string;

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

  test.beforeAll(async () => {
    cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, {
      name: "Wedding album capacity",
      slug: uniqueSlug("paid-album"),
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
  });

  test.afterAll(async () => {
    if (!eventId) return;
    const response = await fetch(`${API}/api/events/${eventId}`, {
      method: "DELETE",
      headers: { Cookie: cookie },
    });
    expect([200, 404]).toContain(response.status);
    sql(`DELETE FROM pixshar_album_purchase WHERE deleted_album_prefix='${eventId}/';
      DELETE FROM pixshar_object_cleanup WHERE key='${eventId}/' AND prefix`);
  });

  test("shows album status, upload limits and expiry across owner and guest views", async ({
    page,
    browser,
  }) => {
    test.setTimeout(80_000);
    await page.clock.setFixedTime(new Date("2040-04-01T00:00:00Z"));
    await page.goto(`${WEB}/admin`);
    const card = page.getByText("Wedding album capacity", { exact: true }).locator("../..");
    await expect(card.getByText("Payment pending", { exact: true })).toBeVisible();
    await expect(card.getByText("View gallery", { exact: true })).toHaveCount(0);
    await page.goto(`${WEB}/admin/events/${eventId}`);
    await expect(page.getByText("Payment pending", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview" })).toHaveCount(0);

    // The schema counts a term in 24-hour days; interval '90 days' would follow the database's clock changes.
    sql(`UPDATE pixshar_album_purchase SET paid_at=timestamptz '2040-06-01 12:34:56+00'-term_days*interval '24 hours',
      expires_at=timestamptz '2040-06-01 12:34:56+00',inventory_next_at=now()+interval '1 day' WHERE event_id='${eventId}'`);
    const entitlementResponse = await fetch(`${API}/api/events/${eventId}/entitlement`, {
      headers: { Cookie: cookie },
    });
    expect(entitlementResponse.status).toBe(200);
    const entitlement = (await entitlementResponse.json()) as { id: string; expiresAt: string };
    expect(entitlement.id).toBe(purchaseId);
    expect(Date.parse(entitlement.expiresAt)).toBe(Date.parse("2040-06-01T12:34:56Z"));
    await page.goto(`${WEB}/admin`);
    await expect(card.getByText("Ready", { exact: true })).toBeVisible();
    await expect(card.getByText("View gallery", { exact: true })).toBeVisible();
    await page.goto(`${WEB}/admin/events/${eventId}`);
    await expect(page.getByText("Storage used or reserved")).toBeVisible();
    await expect(page.getByText("0 B of 5 GB")).toBeVisible();
    await expect(page.getByText("Hosting ends on Jun 1, 2040, 12:34:56 PM UTC")).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview" })).toBeVisible();
    await expect(page.getByText("browse", { exact: true })).toBeVisible();

    const initUpload = page.waitForResponse((response) =>
      response.url().endsWith(`/api/upload/events/${eventId}/photos/init`),
    );
    const directUpload = page.waitForResponse((response) => response.request().method() === "PUT");
    const completeUpload = page.waitForResponse((response) =>
      response.url().endsWith(`/api/upload/events/${eventId}/photos/complete`),
    );
    await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    const init = await initUpload;
    expect(init.status()).toBe(200);
    const uploadedPhoto = ((await init.json()) as { photos: { id: string }[] }).photos[0];
    const put = await directUpload;
    expect(put.request().headers()["if-none-match"]).toBe("*");
    expect(put.status()).toBe(200);
    expect((await completeUpload).status()).toBe(202);
    const deletion = await fetch(`${API}/api/events/${eventId}/photos/${uploadedPhoto.id}`, {
      method: "DELETE",
      headers: { Cookie: cookie },
    });
    expect(deletion.status).toBe(200);
    await page.reload();

    const guestErrors = await browser.newContext();
    let guestErrorsFailed = false;
    try {
      const guestPage = await guestErrors.newPage();
      await trackStreams(guestPage);
      await guestPage.goto(`${WEB}/gallery/${slug}`);
      await guestPage.locator('input[type="password"]').fill("wedding-guest");
      await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
      const openGuestUpload = async () => {
        await guestPage.getByRole("button", { name: "Upload your photos" }).click();
      };
      const uploadGuest = async (message: string) => {
        await guestPage
          .locator('input[type="file"]')
          .setInputFiles("tests/fixtures/media/parity.jpg");
        await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
        await expect(guestPage.getByText(message)).toBeVisible();
      };
      const uploadOwner = async (message: string) => {
        await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
        await expect(page.getByText(message)).toBeVisible();
      };
      await openGuestUpload();
      sql(`INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,"updatedAt")
        VALUES('stage-${eventId}','${eventId}','','','','PENDING',now());
        INSERT INTO pixshar_original_reservation(photo_id,event_id,bytes,reconcile_after)
        VALUES('stage-${eventId}','${eventId}',50000000,now()+interval '1 hour');
        INSERT INTO pixshar_staging_reservation(object_key,event_id,photo_id,bytes,grant_until)
        SELECT '${eventId}/stage-${eventId}/incoming-'||lpad(to_hex(n),64,'0')||'.jpg','${eventId}','stage-${eventId}',50000000,now()+interval '1 hour'
        FROM generate_series(1,100) AS n`);
      const stagingMessage = "Upload space is temporarily full. Please try again later.";
      await uploadOwner(stagingMessage);
      const reselected = page.waitForResponse(
        (response) => response.url().endsWith(`/api/upload/events/${eventId}/photos/init`),
        { timeout: 5000 },
      );
      await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
      expect((await reselected).status()).toBe(409);
      await guestPage
        .locator('input[type="file"]')
        .setInputFiles("tests/fixtures/media/parity.jpg");
      await guestPage
        .locator('input[type="file"]')
        .setInputFiles("tests/fixtures/media/parity.jpg");
      await expect(guestPage.getByRole("button", { name: "Upload 2 photos" })).toBeVisible();
      await guestPage.getByRole("button", { name: "Upload 2 photos" }).click();
      await expect(guestPage.getByText(stagingMessage)).toBeVisible();
      sql(`DELETE FROM photo WHERE id='stage-${eventId}'`);
      await page.reload();
      await guestPage.reload();
      await openGuestUpload();
      sql(`UPDATE pixshar_album_purchase SET inventory_blocked=true WHERE event_id='${eventId}'`);
      const inventoryMessage = "Album storage is being checked. Please try again later.";
      await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
      await expect(
        page.getByText("Storage is being checked. Try uploading again later."),
      ).toBeVisible();
      await expect(page.getByText(inventoryMessage)).toHaveCount(0);
      await uploadGuest(inventoryMessage);
      sql(`UPDATE pixshar_album_purchase SET inventory_blocked=false WHERE event_id='${eventId}'`);
      await page.reload();
      await expect(page.getByText("Hosting ends on Jun 1, 2040, 12:34:56 PM UTC")).toBeVisible();
      await guestPage.reload();
      await openGuestUpload();
      await guestPage
        .locator('input[type="file"]')
        .setInputFiles("tests/fixtures/media/parity.jpg");
      const guestDenied = guestPage.waitForResponse((response) =>
        response.url().endsWith(`/api/gallery/${slug}/upload/init`),
      );
      // Keep the modal mounted to test its upload rejection independently of stream-driven navigation.
      expect(await stopStreams(guestPage)).toBeGreaterThan(0);
      // Only an album's last two seconds answer 403; after them the guest session itself gets 401. Expiry is set
      // as the request leaves, so a slow page cannot use those seconds up.
      await guestPage.route(
        `**/api/gallery/${slug}/upload/init`,
        async (route) => {
          sql(`WITH t AS (SELECT clock_timestamp()+interval '2 seconds' AS expiry)
            UPDATE pixshar_album_purchase SET paid_at=t.expiry-term_days*interval '24 hours',expires_at=t.expiry FROM t
            WHERE event_id='${eventId}'`);
          await route.continue();
        },
        { times: 1 },
      );
      await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
      expect((await guestDenied).status()).toBe(403);
      await expect(
        guestPage.getByText("This album is not currently available for uploads."),
      ).toBeVisible();
      await guestPage.getByRole("button", { name: "Clear" }).click();
      sql(`UPDATE pixshar_album_purchase SET paid_at=now()-(term_days+1)*interval '24 hours',expires_at=now()-interval '24 hours'
        WHERE event_id='${eventId}'`);
      await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
      await expect(
        page.getByText("This album has expired. Photos and downloads are no longer available."),
      ).toBeVisible();
      await uploadGuest("Your session has ended or this album is no longer available.");
      sql(`UPDATE pixshar_album_purchase SET paid_at=timestamptz '2040-06-01 12:34:56+00'-term_days*interval '24 hours',
        expires_at=timestamptz '2040-06-01 12:34:56+00' WHERE event_id='${eventId}'`);
      await page.reload();
    } catch (error) {
      guestErrorsFailed = true;
      throw error;
    } finally {
      await closeGuest(guestErrors, guestErrorsFailed);
    }

    sql(`INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,"updatedAt")
      SELECT 'quota-'||n||'-${eventId}','${eventId}','${eventId}/quota-'||n||'-${eventId}/original.jpg','','','PENDING',now()
      FROM generate_series(1,100) AS n;
      INSERT INTO pixshar_original_reservation(photo_id,event_id,bytes,reconcile_after)
      SELECT id,'${eventId}',CASE WHEN id='quota-100-${eventId}' THEN 49999900 ELSE 50000000 END,
      now()+interval '1 hour' FROM photo WHERE "eventId"='${eventId}'`);
    await page.reload();
    await page.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    const quotaMessage =
      "There is not enough album storage for these photos. Free space or ask the album owner for help.";
    await expect(page.getByText(quotaMessage)).toBeVisible();
    const guest = await browser.newContext();
    let guestFailed = false;
    try {
      const guestPage = await guest.newPage();
      await trackStreams(guestPage);
      await guestPage.goto(`${WEB}/gallery/${slug}`);
      await guestPage.locator('input[type="password"]').fill("wedding-guest");
      await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
      await guestPage.getByRole("button", { name: "Upload your photos" }).click();
      await guestPage
        .locator('input[type="file"]')
        .setInputFiles("tests/fixtures/media/parity.jpg");
      await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
      await expect(guestPage.getByText(quotaMessage)).toBeVisible();
    } catch (error) {
      guestFailed = true;
      throw error;
    } finally {
      await closeGuest(guest, guestFailed);
    }
    sql(
      `UPDATE pixshar_original_reservation SET bytes=50000000 WHERE photo_id='quota-100-${eventId}'`,
    );
    await page.reload();
    await expect(page.getByText("5 GB of 5 GB")).toBeVisible();
    await expect(
      page.getByText("Storage is full. Delete photos or wait for reservations to be released."),
    ).toBeVisible();
    await expect(page.getByText("browse", { exact: true })).not.toBeVisible();

    sql(`DELETE FROM photo WHERE "eventId"='${eventId}';
      UPDATE pixshar_album_purchase SET paid_at=now()-(term_days+1)*interval '24 hours',expires_at=now()-interval '24 hours',
      purge_next_at=now()+interval '1 day' WHERE event_id='${eventId}'`);
    await page.reload();
    await expect(page.getByText("Expired", { exact: true })).toBeVisible();
    await expect(
      page.getByText("This album has expired. Photos and downloads are no longer available."),
    ).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview" })).toHaveCount(0);
    await expect(page.getByText("browse", { exact: true })).toHaveCount(0);
    await page.goto(`${WEB}/admin`);
    await expect(card.getByText("Expired", { exact: true })).toBeVisible();
    await expect(card.getByText("View gallery", { exact: true })).toHaveCount(0);

    sql(`UPDATE pixshar_album_purchase SET paid_at=timestamptz '2040-06-01 12:34:56+00'-term_days*interval '24 hours',
      expires_at=timestamptz '2040-06-01 12:34:56+00' WHERE event_id='${eventId}'`);
    const refreshPage = await page.context().newPage();
    try {
      await refreshPage.clock.install({ time: new Date("2040-06-01T12:34:00Z") });
      await refreshPage.goto(`${WEB}/admin/events/${eventId}`);
      await expect(
        refreshPage.getByRole("heading", { name: "Wedding album capacity" }),
      ).toBeVisible();
      await expect(
        refreshPage.getByText("Hosting ends on Jun 1, 2040, 12:34:56 PM UTC"),
      ).toBeVisible();
      const deleted = await fetch(`${API}/api/events/${eventId}`, {
        method: "DELETE",
        headers: { Cookie: cookie },
      });
      expect(deleted.status).toBe(200);
      const failedRefresh = refreshPage.waitForResponse(
        (result) => result.url().endsWith(`/api/events/${eventId}`) && result.status() === 404,
      );
      await refreshPage.clock.fastForward(57_000);
      await failedRefresh;
      await expect(
        refreshPage.getByRole("heading", { name: "Wedding album capacity" }),
      ).toBeVisible();
    } finally {
      await refreshPage.close();
    }
  });
});
