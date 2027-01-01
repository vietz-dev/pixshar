import { copyFile, truncate } from "node:fs/promises";
import { expect, test } from "@playwright/test";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const MiB = 1024 * 1024;

// Stated intent: videos and oversize files are refused up front with a clear reason.
for (const role of ["owner", "guest"] as const) {
  test(`${role} learns why a file is refused before anything is uploaded`, async ({
    page,
  }, testInfo) => {
    const cookie = await apiSignIn();
    const password = "gallery-pass-123";
    const event = await apiCreateEvent(cookie, {
      name: "Hannah and Jonas",
      slug: uniqueSlug("upload-refusal"),
      password,
    });
    try {
      if (role === "owner") {
        await page.goto(`${WEB}/admin/events/${event.id}`);
      } else {
        await page.context().clearCookies();
        await page.goto(`${WEB}/gallery/${event.slug}`);
        await page.locator('input[type="password"]').fill(password);
        await page.getByRole("button", { name: "Unlock gallery" }).click();
        await page.getByRole("button", { name: "Upload your photos" }).click();
      }
      const photo = "tests/fixtures/media/parity.jpg";
      const sized = async (name: string, bytes: number) => {
        const path = testInfo.outputPath(name);
        await copyFile(photo, path);
        await truncate(path, bytes);
        return path;
      };
      const input = page.locator('input[type="file"]');
      await expect(input).toHaveAttribute("accept", "image/*");

      const reserved: string[][] = [];
      page.on("request", (request) => {
        if (!request.url().endsWith("/init")) return;
        const { files } = request.postDataJSON() as {
          files: { fileName: string }[];
        };
        reserved.push(files.map(({ fileName }) => fileName));
      });
      await input.setInputFiles([
        await sized("IMG_0042.MOV", MiB),
        await sized("IMG_0043.jpg", 50 * MiB + 1),
        photo,
      ]);
      const refusal = page.getByRole("alert").filter({ hasText: "Not added" });
      await expect(refusal).toContainText(
        "Not added: IMG_0042.MOV. Only photos can be uploaded, as JPEG, PNG, WebP or HEIC.",
      );
      await expect(refusal).toContainText(
        "Not added: IMG_0043.jpg. Each photo can be up to 50 MB.",
      );
      if (role === "guest") await page.getByRole("button", { name: "Upload 1 photo" }).click();
      await expect(page.getByText("All 1 photos uploaded", { exact: true })).toBeVisible();
      expect(reserved).toEqual([["parity.jpg"]]);

      await page
        .getByText(role === "owner" ? /Drop photos here/ : "or drag them here")
        .drop({ files: await sized("clip.mp4", MiB) });
      await expect(refusal).toHaveText(
        "Not added: clip.mp4. Only photos can be uploaded, as JPEG, PNG, WebP or HEIC.",
      );
      expect(reserved).toHaveLength(1);
    } finally {
      await apiDeleteEvent(cookie, event.id);
    }
  });
}
