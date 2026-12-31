import { execFileSync } from "node:child_process";
import { test, expect } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe("Approved owner payment states", () => {
  test.use({ locale: "en-US", timezoneId: "UTC" });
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
      name: "Wedding payment status",
      slug: uniqueSlug("payment-status"),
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
    if (purchaseId) {
      sql(`DELETE FROM pixshar_album_purchase WHERE id='${purchaseId}';
        DELETE FROM pixshar_object_cleanup WHERE key='${eventId}/' AND prefix`);
    }
  });

  test("shows payment outcomes without activating from a return URL", async ({ page }) => {
    test.setTimeout(60_000);
    for (const viewport of [
      { width: 1280, height: 800 },
      { width: 375, height: 812 },
    ]) {
      await page.setViewportSize(viewport);
      for (const [status, review, label, description] of [
        [
          "pending",
          false,
          "Payment pending",
          "This album becomes available after payment is confirmed.",
        ],
        [
          "failed",
          false,
          "Payment failed",
          "The payment could not be completed. Try again when checkout is available.",
        ],
        [
          "cancelled",
          false,
          "Payment cancelled",
          "The payment was cancelled. This album has not been activated.",
        ],
        [
          "paid",
          true,
          "Payment under review",
          "Your payment needs review before this album can be activated.",
        ],
      ] as const) {
        sql(
          `UPDATE pixshar_checkout_payment SET status='${status}',review_required=${review} WHERE id='payment${eventId}'`,
        );
        const state = page.waitForResponse((response) =>
          response.url().endsWith(`/api/events/${eventId}/payment`),
        );
        await page.goto(`${WEB}/admin/events/${eventId}?checkout=success`);
        expect((await (await state).json()) as { status: string }).toMatchObject({ status });
        await expect(page.getByText(label, { exact: true })).toBeVisible();
        await Promise.all([
          expect(page.getByText(description, { exact: true })).toBeVisible(),
          expect(page.getByText("A support contact has not been configured.")).toHaveCount(0),
          expect(page.getByRole("button", { name: "Preview" })).toHaveCount(0),
          expect(page.getByRole("button", { name: "Continue to payment" })).toHaveCount(
            process.env.PIXSHAR_STRIPE_TEST_CHECKOUT_ENABLED === "true" && !review ? 1 : 0,
          ),
        ]);
      }
    }
  });

  test("refreshes the server-confirmed state only when the returning owner asks", async ({
    page,
  }) => {
    sql(
      `UPDATE pixshar_checkout_payment SET status='pending',review_required=false WHERE id='payment${eventId}'`,
    );
    await page.clock.install();
    await page.goto(`${WEB}/admin/events/${eventId}?checkout=success`);
    const pending = page.getByText("Payment pending", { exact: true });
    await expect(pending).toBeVisible();
    let requests = 0;
    const paymentPath = `/api/events/${eventId}/payment`;
    page.on("request", (request) => {
      if (request.url().endsWith(paymentPath)) requests++;
    });
    sql(`UPDATE pixshar_checkout_payment SET status='cancelled' WHERE id='payment${eventId}'`);
    await page.clock.fastForward(60_000);
    await expect(pending).toBeVisible();
    expect(requests).toBe(0);

    const refreshed = page.waitForResponse((response) => response.url().endsWith(paymentPath));
    await page.getByRole("button", { name: "Refresh payment status" }).click();
    expect((await refreshed).status()).toBe(200);
    await expect(page.getByText("Payment cancelled", { exact: true })).toBeVisible();
    expect(requests).toBe(1);
    await expect(page.getByRole("button", { name: "Preview" })).toHaveCount(0);
  });
});
