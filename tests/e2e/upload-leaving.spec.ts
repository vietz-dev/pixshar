import { readFile } from "node:fs/promises";
import { expect, test, type Page } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test.describe.configure({ timeout: 60_000 });

const PHOTOS = 6;
const AT_ONCE = 4;

/** Starts an upload whose first group of photos stays on the line until released. */
async function startHeldUpload(page: Page, role: "owner" | "guest") {
  const jpeg = await readFile("tests/fixtures/media/parity.jpg");
  const held = Promise.withResolvers<void>();
  const firstGroup = Promise.withResolvers<void>();
  const upload = { puts: 0, release: held.resolve };
  await page.route(
    (url) => url.searchParams.has("X-Amz-Signature"),
    async (route) => {
      if (route.request().method() === "PUT") {
        if (++upload.puts === AT_ONCE) firstGroup.resolve();
        await held.promise;
      }
      await route.continue();
    },
  );
  await page.locator('input[type="file"]').setInputFiles(
    Array.from({ length: PHOTOS }, (_, i) => ({
      name: `IMG_${i + 1}.jpg`,
      mimeType: "image/jpeg",
      buffer: Buffer.concat([jpeg, Buffer.from(`Pixshar photo ${i + 1}`)]),
    })),
  );
  if (role === "guest") await page.getByRole("button", { name: `Upload ${PHOTOS} photos` }).click();
  await firstGroup.promise;
  return upload;
}

/** Tries to leave the page and answers the browser's own question with staying. */
async function stayWhenBrowserAsks(page: Page, leave: () => void) {
  const question = page.waitForEvent("dialog");
  const leaving = page.evaluate(leave);
  const dialog = await question;
  expect(dialog.type()).toBe("beforeunload");
  await dialog.dismiss();
  await leaving;
}

// Stated intent: the upload window must not lose a running upload, and leaving one asks first.
for (const role of ["owner", "guest"] as const) {
  test(`${role} is asked before leaving a running upload`, async ({ page }) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("upload-leaving"),
      password,
    });
    const question = page.getByRole("alertdialog", {
      name: "Stop the upload?",
    });
    const keep = question.getByRole("button", { name: "Keep uploading" });
    const stop = question.getByRole("button", { name: "Stop upload" });
    const uploading = page.getByText(`Uploading 0 of ${PHOTOS} photos`);
    let upload: Awaited<ReturnType<typeof startHeldUpload>> | undefined;
    try {
      const previous = role === "owner" ? `${WEB}/admin` : `${WEB}/gallery/${event.slug}`;
      if (role === "guest") await page.context().clearCookies();
      await page.goto(previous);
      if (role === "owner") {
        await page.getByText("Hannah and Jonas").first().click();
        await page.waitForURL(`${WEB}/admin/events/${event.id}`);
      } else {
        await page.locator('input[type="password"]').fill(password);
        await page.getByRole("button", { name: "Unlock gallery" }).click();
        await page.getByRole("button", { name: "Upload your photos" }).click();
      }
      const here = page.url();
      upload = await startHeldUpload(page, role);

      // Playwright's own reload waits for a page that staying here never loads.
      await stayWhenBrowserAsks(page, () => location.reload());
      await expect(uploading).toBeVisible();

      if (role === "guest") {
        await page.mouse.click(5, 5);
        await expect(question).toBeHidden();
        await expect(uploading).toBeVisible();
        await page.keyboard.press("Escape");
        await expect(question).toBeVisible();
        await page.keyboard.press("Escape");
        await expect(question).toBeHidden();
        await expect(uploading).toBeVisible();

        // Nothing of the app lies behind an unlocked gallery, so Back leaves the site.
        await stayWhenBrowserAsks(page, () => history.back());
        await expect(uploading).toBeVisible();
        expect(page.url()).toBe(here);

        await page.keyboard.press("Escape");
        await stop.click();
        await expect(uploading).toBeHidden();
      } else {
        await expect(
          page.getByText("Your photos are being processed and appear here by themselves."),
        ).toBeVisible();
        await page.getByRole("button", { name: "Back to events" }).click();
        await keep.click();
        await expect(question).toBeHidden();
        await expect(uploading).toBeVisible();

        await page.evaluate(() => history.back());
        await keep.click();
        await expect(uploading).toBeVisible();
        expect(page.url()).toBe(here);

        await page.evaluate(() => history.back());
        await stop.click();
        await page.waitForURL(previous);
      }
      upload.release();
      await expect
        .poll(
          async () => {
            const response = await fetch(`${WEB}/api/upload/events/${event.id}/photos/status`, {
              headers: { Cookie: cookie },
            });
            return await response.json();
          },
          { timeout: 20_000 },
        )
        .toMatchObject({ total: AT_ONCE, pending: 0, processed: AT_ONCE });
      expect(upload.puts).toBe(AT_ONCE);
    } finally {
      upload?.release();
      await apiDeleteEvent(cookie, event.id);
    }
  });
}

test("guest closes the window without a question once nothing is running", async ({ page }) => {
  const cookie = await apiSignIn();
  const password = "gallery-pass-123";
  const event = await apiCreateEvent(cookie, {
    name: "Garden wedding",
    slug: uniqueSlug("upload-window"),
    password,
  });
  let upload: Awaited<ReturnType<typeof startHeldUpload>> | undefined;
  try {
    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${event.slug}`);
    await page.locator('input[type="password"]').fill(password);
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await page.getByRole("button", { name: "Upload your photos" }).click();
    const uploadWindow = page.getByRole("dialog", {
      name: "Share your photos",
    });
    upload = await startHeldUpload(page, "guest");

    await uploadWindow.getByRole("button").first().click();
    const question = page.getByRole("alertdialog", {
      name: "Stop the upload?",
    });
    await question.getByRole("button", { name: "Keep uploading" }).click();
    upload.release();
    await expect(page.getByText(`All ${PHOTOS} photos uploaded`)).toBeVisible();
    await page.mouse.click(5, 5);
    await expect(uploadWindow).toBeHidden();
    await expect(question).toBeHidden();
  } finally {
    upload?.release();
    await apiDeleteEvent(cookie, event.id);
  }
});
