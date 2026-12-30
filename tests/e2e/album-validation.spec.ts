import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const password = "gallery-pass-123";

test("A refused share link keeps the album and the owner's edit visible", async ({ page }) => {
  const cookie = await apiSignIn();
  const name = "Hannah and Jonas";
  const event = await apiCreateEvent(cookie, { name, slug: uniqueSlug("wedding"), password });
  const pageErrors: Error[] = [];
  page.on("pageerror", (error) => pageErrors.push(error));

  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    await page.getByRole("button", { name: "Edit share link" }).click();
    const link = page.getByPlaceholder("slug");
    const longLink = "a".repeat(101);
    await link.fill(longLink);
    const [refusal] = await Promise.all([
      page.waitForResponse(
        (response) =>
          response.url() === `${WEB}/api/events/${event.id}` &&
          response.request().method() === "PATCH",
      ),
      link.press("Enter"),
    ]);

    expect(refusal.status()).toBe(400);
    await expect(page.getByText("Share link: Use at most 100 characters.")).toBeVisible();
    await expect(page.getByRole("heading", { name })).toBeVisible();
    await expect(link).toHaveValue(longLink);
    expect(pageErrors).toEqual([]);
  } finally {
    await apiDeleteEvent(cookie, event.id);
  }
});

test("Create event names a missing event name before sending the form", async ({ page }) => {
  await page.goto(`${WEB}/admin/events/new`);
  const link = page.getByPlaceholder("slug");
  const galleryPassword = page.getByPlaceholder("Guests enter this to unlock");
  const slug = uniqueSlug("hannah-and-jonas");
  await link.fill(slug);
  await galleryPassword.fill(password);
  let submissions = 0;
  page.on("request", (request) => {
    if (request.url() === `${WEB}/api/events` && request.method() === "POST") submissions += 1;
  });

  await page.getByRole("button", { name: "Create event" }).click();

  await expect(page.getByRole("alert")).toHaveText("Enter an event name.");
  await expect(page.getByPlaceholder("e.g. Marlowe & June")).toBeFocused();
  await expect(link).toHaveValue(slug);
  await expect(galleryPassword).toHaveValue(password);
  expect(submissions).toBe(0);
});

test("Save draft explains an empty suggested link and accepts a corrected link", async ({
  page,
}) => {
  const cookie = await apiSignIn();
  await page.goto(`${WEB}/admin/events/new`);
  const name = page.getByPlaceholder("e.g. Marlowe & June");
  const link = page.getByPlaceholder("slug");
  const draft = page.getByRole("button", { name: "Save draft" });
  await name.fill("Свадьба");
  await page.getByPlaceholder("Guests enter this to unlock").fill(password);

  await draft.click();

  await expect(page.getByRole("alert")).toHaveText(
    "Enter a share link using a–z, 0–9, or hyphens.",
  );
  await expect(link).toBeFocused();
  await expect(name).toHaveValue("Свадьба");
  await link.fill(uniqueSlug("wedding"));
  const [created] = await Promise.all([
    page.waitForResponse(
      (response) =>
        response.url() === `${WEB}/api/events` && response.request().method() === "POST",
    ),
    draft.click(),
  ]);
  expect(created.status()).toBe(201);
  const { id }: { id: string } = await created.json();
  try {
    await expect(page.getByRole("button", { name: "Publish album" })).toBeVisible();
  } finally {
    await apiDeleteEvent(cookie, id);
  }
});

test.describe("German album form", () => {
  test.use({ locale: "de-DE" });

  test("A server-refused description shows a translated limit and keeps the inputs", async ({
    page,
  }) => {
    await page.goto(`${WEB}/admin/events/new`);
    const name = page.getByPlaceholder("z. B. Marlowe & June");
    const description = page.getByPlaceholder("Eine Notiz, die deine Gäste auf dem Cover sehen.");
    const galleryPassword = page.getByPlaceholder("Gäste geben dies zum Entsperren ein");
    const longDescription = "Wir feiern die Hochzeit von Hannah und Jonas. ".repeat(24);
    await name.fill("Hannah und Jonas");
    await description.fill(longDescription);
    await galleryPassword.fill(password);
    const [refusal] = await Promise.all([
      page.waitForResponse(
        (response) =>
          response.url() === `${WEB}/api/events` && response.request().method() === "POST",
      ),
      page.getByRole("button", { name: "Event erstellen" }).click(),
    ]);

    expect(refusal.status()).toBe(400);
    await expect(page.getByRole("alert")).toHaveText(
      "Beschreibung: Verwende höchstens 1000 Zeichen.",
    );
    await expect(name).toHaveValue("Hannah und Jonas");
    await expect(description).toHaveValue(longDescription);
    await expect(galleryPassword).toHaveValue(password);
  });
});
