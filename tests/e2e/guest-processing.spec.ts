import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { API, WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

// A visitor who sent nothing should see album progress, not a claim about their own upload.
test("another guest sees a gallery-wide notice while photos are pending", async ({ page }) => {
  const owner = await apiSignIn();
  const password = "gallery-pass-123";
  const event = await apiCreateEvent(owner, {
    name: "Winter celebration",
    slug: uniqueSlug("guest-processing"),
    password,
  });
  try {
    await page.context().clearCookies();
    await page.goto(`${WEB}/gallery/${event.slug}`);
    await page.locator('input[type="password"]').fill(password);
    await page.getByRole("button", { name: "Unlock gallery" }).click();
    await expect(page.getByRole("button", { name: "Upload your photos" })).toBeVisible();

    const bytes = await Promise.all(
      ["parity.jpg", "exif-6.jpg"].map((name) => readFile(`tests/fixtures/media/${name}`)),
    );
    const headers = { "Content-Type": "application/json", Cookie: owner };
    const uploads = `${API}/api/upload/events/${event.id}/photos`;
    const init = await fetch(`${uploads}/init`, {
      method: "POST",
      headers,
      body: JSON.stringify({
        files: bytes.map((photo, index) => ({
          fileName: `IMG_004${index}.jpg`,
          contentType: "image/jpeg",
          ext: "jpg",
          size: photo.length,
          fileHash: createHash("sha256").update(photo).digest("hex"),
        })),
      }),
    });
    expect(init.status).toBe(200);
    const { photos } = (await init.json()) as { photos: { id: string }[] };

    // Hold storage visibility until the visitor sees the notice, as the worker verifies batches asynchronously.
    const complete = await fetch(`${uploads}/complete`, {
      method: "POST",
      headers,
      body: JSON.stringify({ photoIds: photos.map(({ id }) => id) }),
    });
    expect(complete.status).toBe(202);
    const notice = page.getByText("Photos are being processed. They’ll appear here automatically.");
    await expect(notice).toBeVisible();
  } finally {
    await apiDeleteEvent(owner, event.id);
  }
});
