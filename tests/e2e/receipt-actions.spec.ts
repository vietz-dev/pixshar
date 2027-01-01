import { execFileSync } from "node:child_process";
import { test, expect } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe("Approved owner receipt and support actions", () => {
  test.use({ locale: "en-US", timezoneId: "UTC" });
  test.skip(
    process.env.PIXSHAR_HOSTED_MODE !== "true" ||
      process.env.PIXSHAR_PAID_ALBUMS_ENABLED !== "true" ||
      process.env.PIXSHAR_SUPPORT_EMAIL !== "support@example.com",
    "Requires the disposable hosted paid-album and support fixture",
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
      name: "Wedding payment help",
      slug: uniqueSlug("payment-help"),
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
    if (!/^[a-z0-9]+$/.test(purchaseId)) throw new Error("Invalid purchase fixture");
    sql(`INSERT INTO pixshar_checkout_payment(id,purchase_id,buyer_user_id,buyer_email,status,currency,gross_cents,tax_basis)
      SELECT 'payment${eventId}',p.id,u.id,u.email,'pending','EUR',2400,'Germany; VAT-inclusive'
      FROM pixshar_album_purchase p JOIN event e ON e.id=p.event_id JOIN "user" u ON u.id=e."createdById"
      WHERE p.id='${purchaseId}'`);
  });

  test.afterAll(async () => {
    if (!eventId) return;
    const response = await fetch(`${API}/api/events/${eventId}`, {
      method: "DELETE",
      headers: { Cookie: cookie },
    });
    expect([200, 404]).toContain(response.status);
    sql(`DELETE FROM pixshar_album_activation WHERE purchase_id='${purchaseId}';
      DELETE FROM pixshar_album_purchase WHERE id='${purchaseId}';
      DELETE FROM pixshar_object_cleanup WHERE key='${eventId}/' AND prefix`);
  });

  test("offers configured support and does not invent an unavailable receipt", async ({ page }) => {
    test.setTimeout(60_000);
    await page.goto(`${WEB}/admin/events/${eventId}?checkout=success`);
    await expect(page.getByText("Payment pending", { exact: true })).toBeVisible();
    await expect(page.getByRole("button", { name: "Find receipt" })).toHaveCount(0);
    await expect(page.getByRole("link", { name: "Contact support" })).toHaveAttribute(
      "href",
      "mailto:support@example.com?subject=Pixshar%20album",
    );

    // The schema counts a term in 24-hour days; interval '90 days' would follow the database's clock changes.
    sql(`UPDATE pixshar_album_purchase SET paid_at=now(),expires_at=now()+term_days*interval '24 hours',payment_hold_reason='refunded' WHERE id='${purchaseId}';
      UPDATE pixshar_checkout_payment SET status='refunded',provider_payment_id='pi_test_${eventId}' WHERE id='payment${eventId}';
      INSERT INTO pixshar_album_activation(purchase_id,method,reference,activated_at)
      SELECT id,'stripe','pi_test_${eventId}',paid_at FROM pixshar_album_purchase WHERE id='${purchaseId}'`);
    const check = async (viewport: { width: number; height: number }) => {
      await page.setViewportSize(viewport);
      await page.goto(`${WEB}/admin/events/${eventId}`);
      await expect(page.getByText("Payment refunded", { exact: true })).toBeVisible();
      await expect(page.getByRole("link", { name: "Contact support" })).toHaveAttribute(
        "href",
        "mailto:support@example.com?subject=Pixshar%20album",
      );
      const receipt = page.waitForResponse((response) =>
        response.url().endsWith(`/api/events/${eventId}/receipt`),
      );
      await page.getByRole("button", { name: "Find receipt" }).click();
      expect((await receipt).status()).toBe(503);
      await expect(
        page.getByText("The Stripe receipt is not available yet. Try again later.", {
          exact: true,
        }),
      ).toBeVisible();
      await expect(page.getByRole("link", { name: "Open Stripe receipt" })).toHaveCount(0);
    };
    await check({ width: 1280, height: 800 });
    await check({ width: 375, height: 812 });
  });
});
