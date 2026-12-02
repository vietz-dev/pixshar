import { createHash } from "node:crypto";
import { mkdir } from "node:fs/promises";
import path from "node:path";
import { expect, test, type APIRequestContext, type Page } from "@playwright/test";
import { ADMIN_EMAIL, ADMIN_PASSWORD, WEB, uniqueSlug } from "./helpers.js";

const baseline = process.env.PIXSHAR_TRANSITION_API;
const baselineWeb = process.env.PIXSHAR_TRANSITION_WEB ?? "http://localhost:3000";
const output = process.env.PIXSHAR_SCREENSHOTS;
const password = "winter-fixture-2026";

async function capture(page: Page, file: string) {
  if (!output) return;
  await mkdir(output, { recursive: true });
  await page.screenshot({ path: path.join(output, file), animations: "disabled" });
}

async function syntheticPhoto(page: Page, startColor: string) {
  const data = await page.evaluate((color) => {
    const canvas = document.createElement("canvas");
    canvas.width = 900;
    canvas.height = 600;
    const context = canvas.getContext("2d");
    if (!context) throw new Error("Canvas unavailable");
    const sky = context.createLinearGradient(0, 0, canvas.width, canvas.height);
    sky.addColorStop(0, color);
    sky.addColorStop(1, "#eae1d3");
    context.fillStyle = sky;
    context.fillRect(0, 0, canvas.width, canvas.height);
    context.fillStyle = "#fff6d8";
    context.beginPath();
    context.arc(635, 160, 63, 0, 2 * Math.PI);
    context.fill();
    context.fillStyle = "#29465b";
    context.beginPath();
    context.moveTo(0, 530);
    context.lineTo(220, 260);
    context.lineTo(460, 505);
    context.lineTo(690, 315);
    context.lineTo(900, 490);
    context.lineTo(900, 600);
    context.lineTo(0, 600);
    context.fill();
    return canvas.toDataURL("image/png").split(",")[1];
  }, startColor);
  return Buffer.from(data, "base64");
}

async function uploadLegacyPhoto(api: APIRequestContext, eventId: string, image: Buffer) {
  const init = await api.post(`/api/upload/events/${eventId}/photos/init`, {
    data: {
      photographerName: "Studio Fixture",
      files: [
        {
          fileName: "winter-landscape.png",
          ext: "png",
          contentType: "image/png",
          size: image.length,
          fileHash: createHash("sha256").update(image).digest("hex"),
        },
      ],
    },
  });
  expect(init.ok()).toBeTruthy();
  const { photos } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
  const [photo] = photos;
  const put = await fetch(photo.uploadUrl, {
    method: "PUT",
    headers: { "Content-Type": "image/png" },
    body: image,
  });
  expect(put.ok).toBeTruthy();
  const complete = await api.post(`/api/upload/events/${eventId}/photos/complete`, {
    data: { photoIds: [photo.id] },
  });
  expect(complete.status()).toBe(202);
  return photo.id;
}

test("shares legacy media through Laravel and keeps gallery, uploads and ZIPs usable", async ({
  playwright,
  page,
  browser,
}) => {
  test.skip(!baseline, "Requires the isolated baseline API specified in the port runbook");
  test.setTimeout(150_000);

  const legacy = await playwright.request.newContext({
    baseURL: baseline,
    extraHTTPHeaders: { Origin: baselineWeb },
  });
  const guest = await browser.newContext({
    storageState: { cookies: [], origins: [] },
    viewport: { width: 390, height: 844 },
    isMobile: true,
    hasTouch: true,
    locale: "en-US",
  });
  const slug = uniqueSlug("winter-studio");
  const emptySlug = uniqueSlug("empty-studio");
  const ids: string[] = [];
  let passed = false;
  try {
    expect(
      (
        await legacy.post("/api/auth/sign-in/email", {
          data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD },
        })
      ).ok(),
    ).toBeTruthy();
    const legacyEvent = await legacy.post("/api/events", {
      data: { slug, name: "Winter Studio", password, description: "Synthetic preview gallery" },
    });
    expect(legacyEvent.status()).toBe(201);
    ids.push(((await legacyEvent.json()) as { id: string }).id);

    const emptyPassword = "  Winter Ｓtudio  ";
    const newEvent = await page.request.post(`${WEB}/api/events`, {
      data: { slug: emptySlug, name: "First Session", password: emptyPassword },
    });
    expect(newEvent.status(), await newEvent.text()).toBe(201);
    const created = (await newEvent.json()) as {
      id: string;
      createdAt: string;
      createdById: string;
    };
    ids.push(created.id);
    expect(created.createdAt).toMatch(/Z$/);
    const legacyDetail = await legacy.get(`/api/events/${created.id}`);
    expect(legacyDetail.ok()).toBeTruthy();
    expect((await legacyDetail.json()).password).toBe(emptyPassword);
    expect(
      (
        await legacy.post(`/api/gallery/${emptySlug}/unlock`, {
          data: { password: emptyPassword },
        })
      ).ok(),
    ).toBeTruthy();

    const original = await syntheticPhoto(page, "#6489ac");
    const originalId = await uploadLegacyPhoto(legacy, ids[0], original);
    await expect
      .poll(
        async () => {
          const response = await legacy.get(`/api/events/${ids[0]}`);
          return (await response.json()).photos[0]?.status;
        },
        { timeout: 45_000 },
      )
      .toBe("PROCESSED");

    const publicResponse = await guest.request.get(`${WEB}/api/gallery/${slug}/info`);
    expect(await publicResponse.json()).toEqual({
      id: ids[0],
      name: "Winter Studio",
      description: "Synthetic preview gallery",
    });
    expect((await guest.request.get(`${WEB}/api/gallery/${slug}`)).status()).toBe(401);

    const legacyUnlock = await legacy.post(`/api/gallery/${slug}/unlock`, { data: { password } });
    expect(legacyUnlock.ok()).toBeTruthy();
    const cookie = (await legacy.storageState()).cookies.find(
      ({ name }) => name === `gallery_${slug}`,
    );
    expect(cookie).toBeDefined();
    const transferred = await guest.request.get(`${WEB}/api/gallery/${slug}`, {
      headers: { Cookie: `${cookie?.name}=${cookie?.value}` },
    });
    expect(transferred.ok()).toBeTruthy();
    expect((await transferred.json()).photos[0].id).toBe(originalId);
    expect(
      (
        await guest.request.get(`${WEB}/api/gallery/${emptySlug}`, {
          headers: { Cookie: `gallery_${emptySlug}=${cookie?.value}` },
        })
      ).status(),
    ).toBe(401);

    const mobile = await guest.newPage();
    let releaseInfo!: () => void;
    const blockedInfo = new Promise<void>((resolve) => {
      releaseInfo = resolve;
    });
    await mobile.route(`**/api/gallery/${slug}/info`, async (route) => {
      await blockedInfo;
      await route.continue();
    });
    await mobile.goto(`${WEB}/gallery/${slug}`);
    await expect(mobile.getByRole("status").filter({ hasText: "Loading" })).toBeVisible();
    await capture(mobile, "01-mobile-loading.png");
    releaseInfo();

    await expect(mobile.getByRole("heading", { name: "Winter Studio" })).toBeVisible();
    await capture(mobile, "02-mobile-gate.png");
    const input = mobile
      .getByRole("textbox", { name: "Enter password" })
      .or(mobile.locator("input[type=password]"));
    await input.fill("wrong-password");
    await mobile.getByRole("button", { name: "Unlock gallery" }).tap();
    await expect(mobile.getByText("Invalid password")).toBeVisible();
    await capture(mobile, "03-mobile-error.png");
    await input.fill(password);
    await mobile.getByRole("button", { name: "Unlock gallery" }).tap();
    await expect(mobile).toHaveURL(new RegExp(`/gallery/${slug}/view$`));

    const download = await guest.request.get(
      `${WEB}/api/gallery/${slug}/photos/${originalId}/download`,
    );
    expect(download.ok()).toBeTruthy();
    const { url: originalUrl } = (await download.json()) as { url: string };
    const originalResponse = await guest.request.get(originalUrl);
    expect(originalResponse.ok()).toBeTruthy();
    expect(await originalResponse.body()).toEqual(original);

    const photo = mobile.getByRole("button", { name: "Open photo by Studio Fixture" });
    await expect(photo).toBeVisible();
    await expect
      .poll(async () =>
        mobile
          .getByAltText("Studio Fixture")
          .first()
          .evaluate((img: HTMLImageElement) => img.naturalWidth),
      )
      .toBeGreaterThan(0);
    expect(await mobile.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(
      390,
    );
    await capture(mobile, "04-mobile-gallery.png");

    await mobile.getByRole("button", { name: "Upload your photos" }).tap();
    await mobile.getByRole("textbox", { name: /name/i }).fill("Guest Fixture");
    const guestImage = await syntheticPhoto(page, "#bf7977");
    await mobile.locator("input[type=file]").setInputFiles({
      name: "guest-landscape.png",
      mimeType: "image/png",
      buffer: guestImage,
    });
    const completed = mobile.waitForResponse(
      (response) =>
        response.url().endsWith(`/api/gallery/${slug}/upload/complete`) &&
        response.status() === 202,
    );
    await mobile.getByRole("button", { name: /^upload 1/i }).tap();
    await completed;
    await expect
      .poll(
        async () => {
          const response = await guest.request.get(`${WEB}/api/gallery/${slug}`);
          return (await response.json()).photos.length;
        },
        { timeout: 45_000 },
      )
      .toBe(2);

    await expect
      .poll(
        async () => {
          const response = await guest.request.get(`${WEB}/api/gallery/${slug}/download`);
          const { variants } = (await response.json()) as {
            variants: Record<string, { parts: { url: string | null; photoCount: number }[] }>;
          };
          return Object.values(variants).map(({ parts }) =>
            parts.filter(({ url }) => url).reduce((count, part) => count + part.photoCount, 0),
          );
        },
        { timeout: 60_000, intervals: [1000, 2500, 4000] },
      )
      .toEqual([2, 2]);

    const archive = await guest.request.get(`${WEB}/api/gallery/${slug}/download`);
    const { variants } = (await archive.json()) as {
      variants: Record<string, { parts: { url: string | null }[] }>;
    };
    const parts = [...variants.DISPLAY.parts, ...variants.ORIGINAL.parts];
    await Promise.all(
      parts.map(async ({ url: partUrl }) => {
        expect(partUrl).toBeTruthy();
        const zip = await guest.request.get(partUrl ?? "");
        expect(zip.ok()).toBeTruthy();
        expect((await zip.body()).subarray(0, 4).toString("hex")).toBe("504b0304");
      }),
    );

    await mobile.goto(`${WEB}/gallery/${slug}/download`);
    const partLink = mobile.locator("a[download]").first();
    await expect(partLink).toBeVisible();
    await expect(mobile.getByRole("tab", { name: /^compact/i })).toBeVisible();
    await capture(mobile, "05-mobile-downloads.png");
    await partLink.evaluate((anchor) =>
      anchor.addEventListener("click", (event) => event.preventDefault()),
    );
    await partLink.tap();
    await expect
      .poll(() =>
        mobile.evaluate(
          (eventSlug) =>
            Object.keys(localStorage).some(
              (key) =>
                key.startsWith(`pixshar_dl_${eventSlug}_DISPLAY_part_`) &&
                localStorage.getItem(key) === "1",
            ),
          slug,
        ),
      )
      .toBeTruthy();

    await mobile.goto(`${WEB}/gallery/${emptySlug}`);
    await mobile.locator("input[type=password]").fill(emptyPassword);
    await mobile.getByRole("button", { name: "Unlock gallery" }).tap();
    await expect(mobile.getByText(/no photos yet/i)).toBeVisible();
    await capture(mobile, "06-mobile-empty.png");

    await page.goto(`${WEB}/admin/events/${ids[0]}`);
    const open = page.getByRole("button", { name: "Open photo by Studio Fixture" });
    await open.focus();
    await open.press("Enter");
    await expect(page.getByRole("dialog", { name: "Photo" })).toBeVisible();
    const display = page.getByRole("dialog", { name: "Photo" }).getByAltText("Studio Fixture");
    await expect.poll(() => display.evaluate((image) => getComputedStyle(image).opacity)).toBe("1");
    await capture(page, "07-desktop-lightbox.png");
    await page.keyboard.press("Escape");

    const deletePhoto = page.getByRole("button", { name: "Delete photo", exact: true }).first();
    await deletePhoto.focus();
    await deletePhoto.press("Enter");
    const confirmation = page.getByRole("alertdialog", { name: "Delete this photo?" });
    await expect(confirmation).toBeVisible();
    const cancel = confirmation.getByRole("button", { name: "Cancel" });
    await expect(cancel).toBeFocused();
    await page.keyboard.press("Shift+Tab");
    await expect(confirmation.getByRole("button", { name: "Delete photo" })).toBeFocused();
    await page.keyboard.press("Tab");
    await expect(cancel).toBeFocused();
    await capture(page, "08-desktop-confirmation.png");
    await page.keyboard.press("Escape");
    await expect(confirmation).not.toBeVisible();
    await expect(deletePhoto).toBeFocused();
    await expect(deletePhoto).toBeAttached();
    await capture(page, "09-desktop-event.png");

    const listed = await page.request.get(`${WEB}/api/events`);
    expect(listed.ok()).toBeTruthy();
    const events = (await listed.json()) as { id: string; _count: { photos: number } }[];
    expect(events.find(({ id }) => id === ids[0])).toMatchObject({ _count: { photos: 2 } });

    const photoIds = [originalId];
    const foreign = await page.request.patch(`${WEB}/api/events/${ids[1]}/photos`, {
      data: { photoIds, photographerName: "Wrong event" },
    });
    expect(await foreign.json()).toEqual({ success: true, updated: 0 });
    async function verifyCredit(photographerName: string) {
      const updated = await page.request.patch(`${WEB}/api/events/${ids[0]}/photos`, {
        data: { photoIds, photographerName },
      });
      expect(await updated.json()).toEqual({ success: true, updated: 1 });
      const read = await guest.request.get(`${WEB}/api/gallery/${slug}`);
      const body = (await read.json()) as { photos: { id: string; photographerName: string }[] };
      expect(body.photos.find(({ id }) => id === originalId)?.photographerName).toBe(
        photographerName,
      );
    }

    await verifyCredit("Temporary credit");
    await verifyCredit("Studio Fixture");

    expect((await guest.request.get(`${WEB}/api/admin/backfill/status`)).status()).toBe(401);
    const backfill = await page.request.get(`${WEB}/api/admin/backfill/status`);
    expect(backfill.ok()).toBeTruthy();
    expect((await backfill.json()).total).toBeGreaterThanOrEqual(2);
    const session = await playwright.request.newContext({
      baseURL: WEB,
      extraHTTPHeaders: { Origin: WEB },
    });
    try {
      expect(
        (
          await session.post("/api/auth/sign-in/email", {
            data: { email: ADMIN_EMAIL, password: ADMIN_PASSWORD },
          })
        ).ok(),
      ).toBeTruthy();
      expect((await session.post("/api/auth/sign-out")).ok()).toBeTruthy();
      expect((await session.get("/api/events")).status()).toBe(401);
    } finally {
      await session.dispose();
    }

    passed = true;
    if (process.env.PIXSHAR_KEEP_FIXTURE === "1") {
      console.log(`Preview gallery: ${WEB}/gallery/${slug}`);
      console.log(
        `Preview empty gallery: ${WEB}/gallery/${emptySlug} (password ${JSON.stringify(emptyPassword)})`,
      );
    }
  } finally {
    await guest.close();
    if (!passed || process.env.PIXSHAR_KEEP_FIXTURE !== "1") {
      await Promise.all(ids.map((id) => legacy.delete(`/api/events/${id}`)));
    }
    await legacy.dispose();
  }
});
