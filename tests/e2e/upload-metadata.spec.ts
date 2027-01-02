import { readFile } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

// A zero-byte or extensionless file must not cause the valid photo in the same selection to fail.
for (const role of ["owner", "guest"] as const) {
  test(`${role} can upload the valid photo in a mixed selection`, async ({ page }) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Winter celebration",
      slug: uniqueSlug("mixed-selection"),
      password,
    });
    const guest = role === "guest";
    try {
      if (guest) await page.context().clearCookies();
      await page.goto(`${WEB}/${guest ? `gallery/${event.slug}` : `admin/events/${event.id}`}`);
      if (guest) {
        await page.locator('input[type="password"]').fill(password);
        await page.getByRole("button", { name: "Unlock gallery" }).click();
        await page.getByRole("button", { name: "Upload your photos" }).click();
      }
      const container = guest ? page.getByRole("dialog", { name: "Share your photos" }) : page;
      const jpeg = await readFile("tests/fixtures/media/parity.jpg");
      const other = await readFile("tests/fixtures/media/exif-6.jpg");
      const file = (name: string, buffer: Buffer) => ({ name, buffer, mimeType: "image/jpeg" });
      await container
        .locator('input[type="file"]')
        .setInputFiles([
          file("IMG_0042.jpg", jpeg.subarray(0, 0)),
          file("ceremony-entrance", other),
          file("IMG_0044.jpg", jpeg),
        ]);
      const refusal = container.getByRole("alert").filter({ hasText: "Not added" });
      await expect(refusal).toContainText(
        "Not added: IMG_0042.jpg. Empty files can’t be uploaded.",
      );
      await expect(refusal).toContainText(
        "Not added: ceremony-entrance. File names need an extension, such as .jpg.",
      );
      if (guest) await container.getByRole("button", { name: "Upload 1 photo" }).click();
      await expect(container.getByText("1 photo uploaded", { exact: true })).toBeVisible();
    } finally {
      await apiDeleteEvent(cookie, event.id);
    }
  });
}
