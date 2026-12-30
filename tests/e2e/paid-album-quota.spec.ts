import { execFileSync } from "node:child_process";
import { test, expect } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe("Approved album entitlement owner view", () => {
  test.skip(
    process.env.PIXSHAR_HOSTED_MODE !== "true" ||
      process.env.PIXSHAR_PAID_ALBUMS_ENABLED !== "true",
    "Requires the disposable hosted paid-album fixture",
  );

  let cookie: string;
  let eventId: string;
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
    expect(response.status).toBe(200);
    sql(`DELETE FROM pixshar_album_purchase WHERE deleted_album_prefix='${eventId}/';
      DELETE FROM pixshar_object_cleanup WHERE key='${eventId}/' AND prefix`);
  });

  test("shows reserved capacity and expiry and removes invalid actions at full and expired states", async ({
    page,
  }) => {
    await page.goto(`${WEB}/admin/events/${eventId}`);
    await expect(page.getByText("Payment pending", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview" })).toHaveCount(0);

    sql(`UPDATE pixshar_album_purchase SET paid_at=now()-interval '10 days',expires_at=now()+interval '80 days',
      inventory_next_at=now()+interval '1 day' WHERE event_id='${eventId}'`);
    const response = await fetch(`${API}/api/events/${eventId}/entitlement`, {
      headers: { Cookie: cookie },
    });
    expect(response.status).toBe(200);
    const entitlement = (await response.json()) as { id: string; expiresAt: string };
    expect(entitlement.id).toBe(purchaseId);
    const expectedExpiry = await page.evaluate(
      (expiresAt) =>
        new Intl.DateTimeFormat(undefined, {
          year: "numeric",
          month: "short",
          day: "numeric",
          hour: "2-digit",
          minute: "2-digit",
          second: "2-digit",
          timeZoneName: "short",
        }).format(new Date(expiresAt)),
      entitlement.expiresAt,
    );
    await page.reload();
    await expect(page.getByText("Storage used or reserved")).toBeVisible();
    await expect(page.getByText("0 B of 5 GB")).toBeVisible();
    await expect(page.getByText(`Hosting ends on ${expectedExpiry}`)).toBeVisible();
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

    sql(`INSERT INTO photo(id,"eventId","originalKey","displayKey","thumbKey",status,"updatedAt")
      SELECT 'quota-'||n||'-${eventId}','${eventId}','${eventId}/quota-'||n||'-${eventId}/original.jpg','','','PENDING',now()
      FROM generate_series(1,10) AS n;
      INSERT INTO pixshar_original_reservation(photo_id,event_id,bytes,reconcile_after)
      SELECT id,'${eventId}',500000000,now()+interval '1 hour' FROM photo WHERE "eventId"='${eventId}'`);
    await page.reload();
    await expect(page.getByText("5 GB of 5 GB")).toBeVisible();
    await expect(
      page.getByText("Storage is full. Delete photos or wait for reservations to be released."),
    ).toBeVisible();
    await expect(page.getByText("browse", { exact: true })).not.toBeVisible();

    sql(`DELETE FROM photo WHERE "eventId"='${eventId}';
      UPDATE pixshar_album_purchase SET paid_at=now()-interval '91 days',expires_at=now()-interval '1 day',
      purge_next_at=now()+interval '1 day' WHERE event_id='${eventId}'`);
    await page.reload();
    await expect(page.getByText("Expired", { exact: true })).toBeVisible();
    await expect(
      page.getByText("This album has expired. Photos and downloads are no longer available."),
    ).toBeVisible();
    await expect(page.getByRole("button", { name: "Preview" })).toHaveCount(0);
    await expect(page.getByText("browse", { exact: true })).toHaveCount(0);
  });
});
