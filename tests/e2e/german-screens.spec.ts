import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

// German screens showed the API's English error and status texts.
test.use({ locale: "de-DE" });

const password = "gallery-pass-123";
const name = "Hannah und Jonas";

test.describe("without a session", () => {
  test.use({ storageState: { cookies: [], origins: [] } });

  test("The password form explains a wrong password and the limit in German", async ({ page }) => {
    const cookie = await apiSignIn();
    const album = await apiCreateEvent(cookie, { name, slug: uniqueSlug("german-gate"), password });
    try {
      await page.goto(`${WEB}/gallery/${album.slug}`);
      await page.getByPlaceholder("Passwort eingeben").fill("falsches-passwort");
      const unlock = async () => {
        const [response] = await Promise.all([
          page.waitForResponse((answer) => answer.url().endsWith("/unlock")),
          page.getByRole("button", { name: "Galerie entsperren" }).click(),
        ]);
        return response.status();
      };
      expect(await unlock()).toBe(401);
      await expect(page.getByText("Falsches Passwort", { exact: true })).toBeVisible();

      for (let guess = 2; guess <= 5; guess++) expect(await unlock()).toBe(401);
      expect(await unlock()).toBe(429);
      await expect(
        page.getByText(/^Zu viele Versuche\. Bitte warte \d+ Sekunden\.$/),
      ).toBeVisible();
    } finally {
      await apiDeleteEvent(cookie, album.id);
    }
  });

  test("The sign-in form explains wrong credentials in German", async ({ page }) => {
    await page.goto(`${WEB}/auth/login`);
    await page.locator("input[type='email']").fill("hannah@example.com");
    await page.locator("input[type='password']").fill("falsches-passwort");
    const [response] = await Promise.all([
      page.waitForResponse((answer) => answer.url().endsWith("/api/auth/sign-in/email")),
      page.getByRole("button", { name: "Einloggen" }).click(),
    ]);
    expect(response.status()).toBe(401);
    await expect(page.getByText("E-Mail oder Passwort ist falsch", { exact: true })).toBeVisible();
  });
});

test("A taken share link and the ZIP status are explained in German", async ({ page }) => {
  const cookie = await apiSignIn();
  const album = await apiCreateEvent(cookie, { name, slug: uniqueSlug("german-owner"), password });
  try {
    await page.goto(`${WEB}/admin/events/new`);
    await page.getByPlaceholder("z. B. Marlowe & June").fill(name);
    await page.getByPlaceholder("slug").fill(album.slug);
    await page.getByPlaceholder("Gäste geben dies zum Entsperren ein").fill(password);
    await page.getByRole("button", { name: "Event erstellen" }).click();
    await expect(
      page.getByText("Dieser Freigabelink wird bereits verwendet. Wähle einen anderen."),
    ).toBeVisible();

    await page.goto(`${WEB}/admin/events/${album.id}`);
    await expect(page.getByTestId("download-panel-DISPLAY")).toContainText(
      "Es wurden noch keine ZIP-Dateien erstellt.",
    );
  } finally {
    await apiDeleteEvent(cookie, album.id);
  }
});

test("The owner reaches a German Tools page from the dashboard", async ({ page }) => {
  await page.goto(`${WEB}/admin`);
  await page.getByRole("button", { name: "Werkzeuge" }).click();
  await expect(page.getByRole("heading", { name: "Werkzeuge" })).toBeVisible();
  await expect(page.getByRole("heading", { name: "Unscharfe Vorschaubilder" })).toBeVisible();
});
