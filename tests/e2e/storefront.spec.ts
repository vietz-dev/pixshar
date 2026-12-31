import { test, expect } from "@playwright/test";
import { WEB } from "./helpers.js";

test.describe("Easy event sharing storefront", () => {
  test.use({
    locale: "de-DE",
    storageState: { cookies: [], origins: [] },
  });
  test.skip(
    process.env.PIXSHAR_STOREFRONT_ENABLED !== "true",
    "Requires the isolated storefront preview",
  );

  test("shows the server catalogue, closed sales and a printable anonymous demo at each approved width", async ({
    page,
    request,
  }) => {
    await page.emulateMedia({ reducedMotion: "reduce" });
    const response = await request.get(`${WEB}/api/album-offers`);
    expect(response.ok()).toBeTruthy();
    const offers = (await response.json()) as {
      originalBytes: number;
      termDays: number;
      grossCents: number;
      currency: string;
    }[];
    expect(offers).toHaveLength(4);
    for (const width of [1440, 768, 390, 320]) {
      await page.setViewportSize({ width, height: 900 });
      await page.goto(WEB);
      expect(
        await page.evaluate(() => matchMedia("(prefers-reduced-motion: reduce)").matches),
      ).toBe(true);
      await expect(page.getByRole("heading", { level: 1 })).toHaveText(
        "Erinnerungen teilen. Ganz einfach.",
      );
      await expect(page.getByText(/Ob Hochzeit, Geburtstag oder Familienfest/)).toContainText(
        "Erstellt euer Album in wenigen Schritten und teilt es mit euren Liebsten.",
      );
      for (const offer of offers) {
        const card = page
          .getByRole("heading", { name: `${offer.originalBytes / 1_000_000_000} GB`, exact: true })
          .locator("..")
          .filter({ hasText: `${offer.termDays} Tage` });
        await expect(card).toContainText(
          new Intl.NumberFormat("de-DE", {
            style: "currency",
            currency: offer.currency,
            maximumFractionDigits: 0,
          }).format(offer.grossCents / 100),
        );
      }
      await expect(
        page.getByRole("button", { name: "Verkauf noch nicht geöffnet" }),
      ).toBeDisabled();
      expect(
        await page.evaluate(() => document.documentElement.scrollWidth <= window.innerWidth),
      ).toBeTruthy();
    }
    await page.goto(WEB);
    if (process.env.PIXSHAR_SUPPORT_EMAIL)
      await expect(page.getByRole("link", { name: "Support" })).toHaveAttribute(
        "href",
        `mailto:${process.env.PIXSHAR_SUPPORT_EMAIL}`,
      );
    if (process.env.PIXSHAR_TERMS_URL)
      await expect(page.getByRole("link", { name: "Bedingungen", exact: true })).toHaveAttribute(
        "href",
        process.env.PIXSHAR_TERMS_URL,
      );
    if (process.env.PIXSHAR_PRIVACY_URL)
      await expect(page.getByRole("link", { name: "Datenschutz", exact: true })).toHaveAttribute(
        "href",
        process.env.PIXSHAR_PRIVACY_URL,
      );
    await page.keyboard.press("Tab");
    await expect(page.getByRole("link", { name: "Pixshar Startseite" })).toBeFocused();
    await page.getByRole("link", { name: "Demo ansehen" }).focus();
    await page.keyboard.press("Enter");
    await expect(page).toHaveURL(/\/demo$/);
    await expect(page.getByText(/öffentliche Vorschau/)).toBeVisible();
    const photo = page.getByRole("button", { name: "Foto von Céline Druguet öffnen" });
    await expect(page.getByRole("img", { name: "Céline Druguet" })).toHaveCSS(
      "transition-duration",
      "0s",
    );
    await photo.focus();
    await page.keyboard.press("Enter");
    await expect(page.getByRole("dialog", { name: "Foto" })).toBeVisible();
    await page.keyboard.press("ArrowRight");
    await expect(
      page.getByRole("dialog", { name: "Foto" }).getByText("Jonathan Borba"),
    ).toBeVisible();
    await page.keyboard.press("Escape");
    await expect(page.getByRole("dialog", { name: "Foto" })).toHaveCount(0);
    const qr = await request.get(`${WEB}/demo/qr`);
    expect(qr.status()).toBe(200);
    expect(qr.headers()["content-type"]).toContain("image/png");
    await page.emulateMedia({ media: "print" });
    await expect(
      page.getByRole("img", { name: "QR-Code zum öffentlichen Beispielalbum" }),
    ).toBeVisible();
  });
});

test("Approved publication gate keeps the storefront and demo closed by default", async ({
  request,
}) => {
  test.skip(process.env.PIXSHAR_STOREFRONT_ENABLED === "true", "Requires the default-off fixture");
  const root = await request.get(`${WEB}/`, { maxRedirects: 0 });
  expect(root.status()).toBe(302);
  expect(root.headers().location).toBe("/admin");
  expect((await request.get(`${WEB}/demo`)).status()).toBe(404);
  expect((await request.get(`${WEB}/demo/qr`)).status()).toBe(404);
});
