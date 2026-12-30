import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { join } from "node:path";
import { expect, test } from "@playwright/test";
import { authedFetch, uploadSigned, waitUntilProcessed } from "../api/helpers.js";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

test("the album owner can download either ready ZIP without unlocking the guest gallery", async ({
  page,
}) => {
  test.setTimeout(60_000);
  const cookie = await apiSignIn();
  const event = await apiCreateEvent(cookie, {
    name: "Museum visit",
    slug: uniqueSlug("museum-visit"),
    password: "museum-visit-guests",
  });
  try {
    const file = await readFile(
      join(process.cwd(), "pixshar-go", "pixshar", "testdata", "bell-100px.heic"),
    );
    const photoAPI = `/api/upload/events/${event.id}/photos`;
    const init = await authedFetch(`${photoAPI}/init`, cookie, {
      method: "POST",
      body: JSON.stringify({
        files: [
          {
            fileName: "Bell X-1.heic",
            ext: "heic",
            contentType: "image/heic",
            size: file.length,
            fileHash: createHash("sha256").update(file).digest("hex"),
          },
        ],
      }),
    });
    expect(init.status).toBe(200);
    const {
      photos: [photo],
    } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
    await uploadSigned(photo.uploadUrl, file, "image/heic");
    const complete = await authedFetch(`${photoAPI}/complete`, cookie, {
      method: "POST",
      body: JSON.stringify({ photoIds: [photo.id] }),
    });
    expect(complete.status).toBe(202);
    await waitUntilProcessed(cookie, event.id, 20_000);

    const archiveAPI = `/api/events/${event.id}/download`;
    const qualities = ["DISPLAY", "ORIGINAL"];
    await Promise.all(
      qualities.map(async (quality) => {
        const build = await authedFetch(`${archiveAPI}/build-now?quality=${quality}`, cookie, {
          method: "POST",
        });
        expect(build.ok).toBe(true);
      }),
    );
    await expect
      .poll(
        async () =>
          Promise.all(
            qualities.map(async (quality) => {
              const result = await authedFetch(`${archiveAPI}/status?quality=${quality}`, cookie);
              expect(result.ok).toBe(true);
              return (await result.json()).status;
            }),
          ),
        { timeout: 15_000 },
      )
      .toEqual(["READY", "READY"]);

    await page.goto(`${WEB}/admin/events/${event.id}`);
    // The panel confirms the browser has received live status, not just that the API is ready.
    await page
      .getByTestId("download-panel-DISPLAY")
      .getByText("Ready", { exact: true })
      .waitFor({ timeout: 15_000 });
    const downloadAll = page.getByRole("button", { name: /^Download all/ });
    await expect(downloadAll).toBeEnabled({ timeout: 5_000 });
    await downloadAll.click();
    await expect(page.getByRole("button", { name: "Back to album" })).toBeVisible();

    const part = page.getByRole("link", { name: /Download Gallery/ });
    const expectZip = async (tab: RegExp, filename: string) => {
      await page.getByRole("tab", { name: tab }).click();
      const downloaded = page.waitForEvent("download");
      await part.click();
      const zip = await downloaded;
      expect(zip.suggestedFilename()).toBe(filename);
      const bytes = await readFile(await zip.path());
      expect(bytes.subarray(0, 4).toString("hex")).toBe("504b0304");
    };
    await expectZip(/^Compact/, `${event.slug}-kompakt.zip`);
    await expectZip(/^Original/, `${event.slug}.zip`);
  } finally {
    await apiDeleteEvent(cookie, event.id);
  }
});
