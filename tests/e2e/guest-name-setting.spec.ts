import { expect as baseExpect, test, type BrowserContext, type Page } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

// Each test takes up to 30 steps across an owner's and a guest's browser. On a busy machine that takes
// over 30 seconds, and a single step, such as opening the gallery, over the usual 5.
test.describe.configure({ timeout: 90_000 });
const expect = baseExpect.configure({ timeout: 30_000 });

// The notice closes itself after two seconds, so watch for it before the click that causes it.
async function toggleNameRequirementUntilSaved(page: Page) {
  await Promise.all([
    page.getByText("Guest name setting saved").waitFor(),
    page.getByText("Require guests to enter their name").click(),
  ]);
}

// Call before opening a gallery whose name policy answers a test holds back.
async function prepareHeldPolicy(guest: BrowserContext) {
  await guest.clock.install();
  // Connecting the live feed reloads the gallery, name policy included. On a busy machine that lands
  // while an answer is held, and the page then ignores the held answer.
  await guest.route("**/photos/stream", () => {});
}

// The gallery drops a name policy request that takes too long and asks again. On a busy machine a test
// holds one past that limit and never sees its answer, so the guest's clock stands still meanwhile.
async function pauseGuestClock(guest: BrowserContext) {
  // The clock only pauses at a moment still ahead of it, and it runs on until this call arrives.
  await guest.clock.pauseAt(Date.now() + 3_600_000);
}

test("Owner choice controls whether an account-free guest must enter a name", async ({
  page,
  browser,
}) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("guest-name"),
    password: "gallery-pass-123",
  });
  const guest = await browser.newContext({
    viewport: { width: 390, height: 844 },
  });
  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    const setting = page.getByRole("checkbox", {
      name: "Require guests to enter their name",
    });
    await expect(setting).not.toBeChecked();
    await toggleNameRequirementUntilSaved(page);
    await expect(setting).toBeChecked();
    await page.reload();
    await expect(setting).toBeChecked();

    const guestPage = await guest.newPage();
    await guestPage.goto(`${WEB}/gallery/${event.slug}`);
    await guestPage.locator('input[type="password"]').fill("gallery-pass-123");
    await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    const submit = guestPage.getByRole("button", { name: "Upload 1 photo" });
    await expect(submit).toBeDisabled();
    await page.getByText("Require guests to enter their name").click();
    await expect(guestPage.getByLabel("Your name (optional)")).toBeVisible();
    await expect(submit).toBeEnabled();
    await page.getByText("Require guests to enter their name").click();
    await expect(guestPage.getByLabel("Your name (required)")).toBeVisible();
    await guestPage.getByLabel("Your name (required)").fill("   ");
    await expect(submit).toBeDisabled();
    await guestPage.getByLabel("Your name (required)").fill("Alex");
    await expect(submit).toBeEnabled();
    await submit.click();
    await expect(
      guestPage
        .getByRole("dialog", { name: "Share your photos" })
        .getByRole("button", { name: "Close", exact: true }),
    ).toHaveCount(2);

    await page.getByText("Require guests to enter their name").click();
    await expect(setting).not.toBeChecked();
    await page.reload();
    await expect(setting).not.toBeChecked();
    await guestPage.reload();
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.png");
    await expect(guestPage.getByLabel("Your name (optional)")).toBeVisible();
    await expect(guestPage.getByRole("button", { name: "Upload 1 photo" })).toBeEnabled();
    await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
    await expect(
      guestPage
        .getByRole("dialog", { name: "Share your photos" })
        .getByRole("button", { name: "Close", exact: true }),
    ).toHaveCount(2);
  } finally {
    await guest.close();
    await apiDeleteEvent(cookie, event.id);
  }
});

test("A guest with selected files can recover when the owner starts requiring names", async ({
  page,
  browser,
}) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("policy-change"),
    password: "gallery-pass-123",
  });
  const guest = await browser.newContext({ viewport: { width: 320, height: 568 } });
  let releasePolicy = () => {};
  let releaseLaterPolls = () => {};
  try {
    await prepareHeldPolicy(guest);
    await page.goto(`${WEB}/admin/events/${event.id}`);
    const guestPage = await guest.newPage();
    await guestPage.goto(`${WEB}/gallery/${event.slug}`);
    await guestPage.locator('input[type="password"]').fill("gallery-pass-123");
    await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
    await expect(guestPage.getByRole("button", { name: "Upload your photos" })).toBeVisible();
    const openGallery = await guest.newPage();
    await openGallery.goto(`${WEB}/gallery/${event.slug}/view`);
    await expect(openGallery.getByRole("button", { name: "Upload your photos" })).toBeVisible();
    await pauseGuestClock(guest);
    let markPolicyStarted = () => {};
    const heldPolicy = new Promise<void>((resolve) => {
      releasePolicy = resolve;
    });
    const policyStarted = new Promise<void>((resolve) => {
      markPolicyStarted = resolve;
    });
    let firstPolicy = true;
    const laterPolls = new Promise<void>((resolve) => {
      releaseLaterPolls = resolve;
    });
    await guestPage.route(`**/api/gallery/${event.slug}/upload/policy`, async (route) => {
      if (!firstPolicy) {
        await laterPolls;
        return route.continue();
      }
      firstPolicy = false;
      markPolicyStarted();
      await heldPolicy;
      await route.fulfill({ json: { guestNameRequired: false } });
    });
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await policyStarted;
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    await expect(guestPage.getByRole("button", { name: "Upload 1 photo" })).toBeEnabled();
    const selectedTitle = guestPage.getByText("1 photo selected");
    await expect(selectedTitle).toBeVisible();
    expect((await selectedTitle.boundingBox())!.width).toBeGreaterThan(100);
    await toggleNameRequirementUntilSaved(page);
    const refresh = openGallery.waitForResponse(
      (response) =>
        response.url().endsWith(`/api/gallery/${event.slug}/upload/policy`) &&
        response.request().method() === "GET",
    );
    await openGallery.getByRole("button", { name: "Upload your photos" }).click();
    await refresh;
    await expect(openGallery.getByLabel("Your name (required)")).toBeVisible();
    await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
    await expect(
      guestPage.getByText(
        "The gallery owner now requires a name. Enter one to retry your selected photos.",
      ),
    ).toBeVisible();
    await expect(
      guestPage.getByText("Your name will be shown with your photos to other guests."),
    ).toBeVisible();
    // The page asks again only once it has dealt with the outdated answer.
    const nextPolicy = guestPage.waitForRequest((request) =>
      request.url().endsWith(`/api/gallery/${event.slug}/upload/policy`),
    );
    releasePolicy();
    await nextPolicy;
    await expect(guestPage.getByLabel("Your name (required)")).toBeVisible();
    await guest.clock.resume();
    releaseLaterPolls();
    const failureTitle = guestPage.getByText("0 uploaded · 1 failed");
    await expect(failureTitle).toBeVisible();
    expect((await failureTitle.boundingBox())!.width).toBeGreaterThan(100);
    const retry = guestPage.getByRole("button", { name: "Retry", exact: true });
    await expect(retry).toBeDisabled();
    await guestPage.getByLabel("Your name (required)").fill("Alex");
    await expect(
      guestPage.getByText(
        "The gallery owner now requires a name. Enter one to retry your selected photos.",
      ),
    ).not.toBeVisible();
    await expect(retry).toBeEnabled();
    await retry.click();
    await expect(
      guestPage
        .getByRole("dialog", { name: "Share your photos" })
        .getByRole("button", { name: "Close", exact: true }),
    ).toHaveCount(2);
    await expect(
      guestPage.getByText(
        "The gallery owner now requires a name. Enter one to retry your selected photos.",
      ),
    ).not.toBeVisible();
  } finally {
    releasePolicy();
    releaseLaterPolls();
    await guest.close();
    await apiDeleteEvent(cookie, event.id);
  }
});

test("A delayed name rejection cannot undo a newer optional policy", async ({ page, browser }) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("policy-waived"),
    password: "gallery-pass-123",
  });
  const guest = await browser.newContext({ viewport: { width: 390, height: 844 } });
  let releasePoll = () => {};
  let releaseRejection = () => {};
  let releaseLaterPolls = () => {};
  try {
    await prepareHeldPolicy(guest);
    await page.goto(`${WEB}/admin/events/${event.id}`);
    const guestPage = await guest.newPage();
    await guestPage.goto(`${WEB}/gallery/${event.slug}`);
    await guestPage.locator('input[type="password"]').fill("gallery-pass-123");
    await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
    await expect(guestPage.getByRole("button", { name: "Upload your photos" })).toBeVisible();
    await pauseGuestClock(guest);
    let markPollStarted = () => {};
    const pollStarted = new Promise<void>((resolve) => {
      markPollStarted = resolve;
    });
    const heldPoll = new Promise<void>((resolve) => {
      releasePoll = resolve;
    });
    const laterPolls = new Promise<void>((resolve) => {
      releaseLaterPolls = resolve;
    });
    let pollCount = 0;
    await guestPage.route(`**/api/gallery/${event.slug}/upload/policy`, async (route) => {
      pollCount += 1;
      markPollStarted();
      await (pollCount === 1 ? heldPoll : laterPolls);
      await route.continue();
    });
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await pollStarted;
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    await expect(guestPage.getByRole("button", { name: "Upload 1 photo" })).toBeEnabled();
    await page.getByText("Require guests to enter their name").click();
    await expect(
      page.getByRole("checkbox", { name: "Require guests to enter their name" }),
    ).toBeChecked();
    let markRejected = () => {};
    const heldRejection = new Promise<void>((resolve) => {
      releaseRejection = resolve;
    });
    const rejectionStarted = new Promise<void>((resolve) => {
      markRejected = resolve;
    });
    await guestPage.route(`**/api/gallery/${event.slug}/upload/init`, async (route) => {
      const response = await route.fetch();
      expect(response.status()).toBe(400);
      markRejected();
      await heldRejection;
      await route.fulfill({ response });
    });
    await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
    await rejectionStarted;
    await page.getByText("Require guests to enter their name").click();
    await expect(
      page.getByRole("checkbox", { name: "Require guests to enter their name" }),
    ).not.toBeChecked();
    const freshPolicy = guestPage.waitForResponse((response) =>
      response.url().endsWith(`/api/gallery/${event.slug}/upload/policy`),
    );
    releasePoll();
    await (await freshPolicy).finished();
    // The page asks again only once it has taken in the newer answer.
    const nextPolicy = guestPage.waitForRequest((request) =>
      request.url().endsWith(`/api/gallery/${event.slug}/upload/policy`),
    );
    await guest.clock.resume();
    await nextPolicy;
    const rejection = guestPage.waitForResponse((response) =>
      response.url().endsWith(`/api/gallery/${event.slug}/upload/init`),
    );
    releaseRejection();
    await (await rejection).finished();
    await guestPage.evaluate(
      () =>
        new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        ),
    );
    const retry = guestPage.getByRole("button", { name: "Retry", exact: true });
    await expect(retry).toBeVisible();
    await expect(guestPage.getByLabel("Your name (optional)")).toBeVisible();
    await expect(retry).toBeEnabled();
    releaseLaterPolls();
    await guestPage.unroute(`**/api/gallery/${event.slug}/upload/init`);
    await retry.click();
    await expect(
      guestPage
        .getByRole("dialog", { name: "Share your photos" })
        .getByRole("button", { name: "Close", exact: true }),
    ).toHaveCount(2);
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.png");
    await page.getByText("Require guests to enter their name").click();
    await expect(guestPage.getByLabel("Your name (required)")).toBeVisible();
    await expect(
      guestPage.getByText(
        "The gallery owner now requires a name. Enter one to retry your selected photos.",
      ),
    ).not.toBeVisible();
  } finally {
    releasePoll();
    releaseLaterPolls();
    releaseRejection();
    await guest.close();
    await apiDeleteEvent(cookie, event.id);
  }
});

test("A delayed photo refresh cannot undo the owner's saved guest policy", async ({
  page,
  browser,
}) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("owner-policy"),
    password: "gallery-pass-123",
  });
  const guest = await browser.newContext({ viewport: { width: 390, height: 844 } });
  let releaseRefresh = () => {};
  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    const setting = page.getByRole("checkbox", { name: "Require guests to enter their name" });
    await expect(setting).not.toBeChecked();
    let markRefresh = () => {};
    const heldRefresh = new Promise<void>((resolve) => {
      releaseRefresh = resolve;
    });
    const refreshStarted = new Promise<void>((resolve) => {
      markRefresh = resolve;
    });
    await page.route(`**/api/events/${event.id}`, async (route) => {
      if (route.request().method() !== "GET") return route.continue();
      const response = await route.fetch();
      markRefresh();
      await heldRefresh;
      await route.fulfill({ response });
    });
    const guestPage = await guest.newPage();
    await guestPage.goto(`${WEB}/gallery/${event.slug}`);
    await guestPage.locator('input[type="password"]').fill("gallery-pass-123");
    await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
    await refreshStarted;
    await page.getByText("Require guests to enter their name").click();
    await expect(setting).toBeChecked();
    const refreshed = page.waitForResponse(
      (response) =>
        response.url().endsWith(`/api/events/${event.id}`) && response.request().method() === "GET",
    );
    releaseRefresh();
    await (await refreshed).finished();
    await page.evaluate(
      () =>
        new Promise<void>((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(() => resolve())),
        ),
    );
    await expect(setting).toBeChecked();
  } finally {
    releaseRefresh();
    await guest.close();
    await apiDeleteEvent(cookie, event.id);
  }
});

test("A name entered during a rejected upload does not trigger a stale prompt", async ({
  page,
  browser,
}) => {
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Hannah and Jonas",
    slug: uniqueSlug("name-in-flight"),
    password: "gallery-pass-123",
  });
  const guest = await browser.newContext({ viewport: { width: 390, height: 844 } });
  let releasePoll = () => {};
  let releaseRejection = () => {};
  try {
    await page.goto(`${WEB}/admin/events/${event.id}`);
    const guestPage = await guest.newPage();
    await guestPage.goto(`${WEB}/gallery/${event.slug}`);
    await guestPage.locator('input[type="password"]').fill("gallery-pass-123");
    await guestPage.getByRole("button", { name: "Unlock gallery" }).click();
    await guestPage.getByRole("button", { name: "Upload your photos" }).click();
    await guestPage.locator('input[type="file"]').setInputFiles("tests/fixtures/media/parity.jpg");
    await expect(guestPage.getByRole("button", { name: "Upload 1 photo" })).toBeEnabled();
    const heldPoll = new Promise<void>((resolve) => {
      releasePoll = resolve;
    });
    await guestPage.route(`**/api/gallery/${event.slug}/upload/policy`, async (route) => {
      await heldPoll;
      await route.continue();
    });
    await page.getByText("Require guests to enter their name").click();
    await expect(
      page.getByRole("checkbox", { name: "Require guests to enter their name" }),
    ).toBeChecked();
    let markRejected = () => {};
    const heldRejection = new Promise<void>((resolve) => {
      releaseRejection = resolve;
    });
    const rejectionStarted = new Promise<void>((resolve) => {
      markRejected = resolve;
    });
    await guestPage.route(`**/api/gallery/${event.slug}/upload/init`, async (route) => {
      const response = await route.fetch();
      expect(response.status()).toBe(400);
      markRejected();
      await heldRejection;
      await route.fulfill({ response });
    });
    await guestPage.getByRole("button", { name: "Upload 1 photo" }).click();
    await rejectionStarted;
    await guestPage.getByLabel("Your name (optional)").fill("Alex");
    releasePoll();
    const rejection = guestPage.waitForResponse((response) =>
      response.url().endsWith(`/api/gallery/${event.slug}/upload/init`),
    );
    releaseRejection();
    await (await rejection).finished();
    await expect(guestPage.getByRole("button", { name: "Retry", exact: true })).toBeEnabled();
    await expect(
      guestPage.getByText(
        "The gallery owner now requires a name. Enter one to retry your selected photos.",
      ),
    ).not.toBeVisible();
  } finally {
    releasePoll();
    releaseRejection();
    await guest.close();
    await apiDeleteEvent(cookie, event.id);
  }
});
