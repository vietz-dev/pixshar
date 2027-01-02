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

test("Save draft explains an emptied link and accepts a corrected link", async ({ page }) => {
  const cookie = await apiSignIn();
  await page.goto(`${WEB}/admin/events/new`);
  const name = page.getByPlaceholder("e.g. Marlowe & June");
  const link = page.getByPlaceholder("slug");
  const draft = page.getByRole("button", { name: "Save draft" });
  await name.fill("Свадьба");
  await link.fill("");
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

// Intent, from a fault an end-to-end pass as an album owner found: a share link keeps German
// letters readable and is never suggested empty, whatever script the album name uses.
test("An edited share link keeps German letters readable", async ({ page }) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Jäger & Groß",
    slug: uniqueSlug("wedding"),
    password,
  });
  const suffix = uniqueSlug("2027");

  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    await page.getByRole("button", { name: "Edit share link" }).click();
    const link = page.getByPlaceholder("slug");
    await link.fill(`Jäger & Groß ${suffix}`);
    await link.press("Enter");

    // The hidden QR print sheet holds the same address.
    await expect(
      page
        .getByText(`${WEB}/gallery/jaeger-gross-${suffix}`, { exact: true })
        .filter({ visible: true }),
    ).toBeVisible();
  } finally {
    await apiDeleteEvent(cookie, event.id);
  }
});

test("An album with a Japanese name gets a share link that opens it", async ({ page }) => {
  const cookie = await apiSignIn();
  const name = "佐藤と鈴木の結婚式";
  await page.goto(`${WEB}/admin/events/new`);
  await page.getByPlaceholder("e.g. Marlowe & June").fill(name);
  await page.getByPlaceholder("Guests enter this to unlock").fill(password);
  const link = page.getByPlaceholder("slug");
  await expect(link).toHaveValue(/^album-[a-z0-9]{6}$/);
  const slug = await link.inputValue();
  const [created] = await Promise.all([
    page.waitForResponse(
      (response) =>
        response.url() === `${WEB}/api/events` && response.request().method() === "POST",
    ),
    page.getByRole("button", { name: "Create event" }).click(),
  ]);
  expect(created.status()).toBe(201);
  const { id }: { id: string } = await created.json();

  try {
    await page.goto(`${WEB}/gallery/${slug}`);
    await expect(page.getByRole("heading", { name })).toBeVisible();
  } finally {
    await apiDeleteEvent(cookie, id);
  }
});

// Intent, from three faults found while fixing the suggested links: a link can be typed with
// hyphens, an edited link that cannot be used is explained, and letters such as ø, æ and ł stay
// readable.
test("A typed share link keeps its hyphens and is saved without a trailing one", async ({
  page,
}) => {
  const cookie = await apiSignIn();
  await page.goto(`${WEB}/admin/events/new`);
  await page.getByPlaceholder("e.g. Marlowe & June").fill("Wedding in Potsdam");
  await page.getByPlaceholder("Guests enter this to unlock").fill(password);
  const link = page.getByPlaceholder("slug");
  const slug = uniqueSlug("hannah-and-jonas");
  await link.fill("");
  await link.pressSequentially(`${slug}-`);
  await expect(link).toHaveValue(`${slug}-`);

  const [created] = await Promise.all([
    page.waitForResponse(
      (response) =>
        response.url() === `${WEB}/api/events` && response.request().method() === "POST",
    ),
    link.press("Enter"),
  ]);
  expect(created.status()).toBe(201);
  const event: { id: string; slug: string } = await created.json();
  try {
    expect(event.slug).toBe(slug);
  } finally {
    await apiDeleteEvent(cookie, event.id);
  }
});

test("Saving a link without Latin letters or digits explains what to enter", async ({ page }) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "佐藤と鈴木の結婚式",
    slug: uniqueSlug("wedding"),
    password,
  });

  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    await page.getByRole("button", { name: "Edit share link" }).click();
    const link = page.getByPlaceholder("slug");
    await link.fill("佐藤と鈴木");
    await page.getByRole("button", { name: "Save link" }).click();

    await expect(page.getByText("Enter a share link using a–z, 0–9, or hyphens.")).toBeVisible();
    await expect(link).toHaveValue("佐藤と鈴木");
  } finally {
    await apiDeleteEvent(cookie, event.id);
  }
});

test("The suggested link spells out letters that are more than a plain letter with an accent", async ({
  page,
}) => {
  await page.goto(`${WEB}/admin/events/new`);
  const name = page.getByPlaceholder("e.g. Marlowe & June");
  const link = page.getByPlaceholder("slug");

  await name.fill("Søren & Małgorzata Æbelø");
  await expect(link).toHaveValue("soren-malgorzata-aebelo");
  await name.fill("Þórunn Guðmundsdóttir & Đorđe Yıldız");
  await expect(link).toHaveValue("thorunn-gudmundsdottir-dorde-yildiz");
});

test.describe("German album form", () => {
  test.use({ locale: "de-DE" });

  test("The suggested link spells out umlauts and ß", async ({ page }) => {
    await page.goto(`${WEB}/admin/events/new`);
    const name = page.getByPlaceholder("z. B. Marlowe & June");
    const link = page.getByPlaceholder("slug");

    await name.fill("Müller & Jäger Hochzeit");
    await expect(link).toHaveValue("mueller-jaeger-hochzeit");
    await name.fill("Übung Ömer Ärzte GROẞ");
    await expect(link).toHaveValue("uebung-oemer-aerzte-gross");
    // Text copied from a macOS file name holds each umlaut as a letter and a combining mark.
    await name.fill("Scho\u0308nes Fest in der Schloßstraße");
    await expect(link).toHaveValue("schoenes-fest-in-der-schlossstrasse");
  });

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
