import { randomBytes } from "node:crypto";
import { expect, test as base } from "@playwright/test";
import { authedFetch, uploadAndProcessPhoto, type TestEvent } from "../api/helpers.js";
import { WEB, apiCreateEvent, apiDeleteEvent, apiSignIn, uniqueSlug } from "./helpers.js";

const test = base.extend<{ album: TestEvent }>({
  album: async ({ browserName }, use) => {
    const cookie = await apiSignIn();
    const name = "Hannah and Jonas";
    const album = await apiCreateEvent(cookie, {
      name,
      slug: uniqueSlug(`owner-album-${browserName}`),
      password: "gallery-pass-123",
    });
    try {
      await use({ ...album, name });
    } finally {
      await apiDeleteEvent(cookie, album.id);
    }
  },
});

// A deleted album or a mistyped address left the owner on a blank page.
test("A missing album says so and leads back to the events", async ({ page }) => {
  await page.goto(`${WEB}/admin/events/cc93ea8fcb7c6a70b28ac5f9e`);
  await expect(page.getByRole("heading", { name: "This album does not exist" })).toBeVisible();
  await page.getByRole("button", { name: "Back to events" }).click();
  await expect(page).toHaveURL(`${WEB}/admin`);
});

// The page asked for an upload while uploaded photos were still on their way.
test("An album whose first photo is not processed yet does not ask for an upload", async ({
  page,
  album,
}) => {
  const cookie = await apiSignIn();
  const init = await authedFetch(`/api/upload/events/${album.id}/photos/init`, cookie, {
    method: "POST",
    body: JSON.stringify({
      files: ["DSC_0042.jpg", "DSC_0043.jpg"].map((fileName) => ({
        fileName,
        ext: "jpg",
        contentType: "image/jpeg",
        size: 4_200_000,
        fileHash: randomBytes(32).toString("hex"),
      })),
    }),
  });
  expect(init.status).toBe(200);
  const { photos } = (await init.json()) as { photos: { id: string }[] };
  // Only a confirmed photo is on its way. The worker looks for the files of a confirmed group
  // itself, so without them these stay unprocessed for as long as the test needs.
  const complete = await authedFetch(`/api/upload/events/${album.id}/photos/complete`, cookie, {
    method: "POST",
    body: JSON.stringify({ photoIds: photos.map(({ id }) => id) }),
  });
  expect(complete.status).toBe(202);

  await page.goto(`${WEB}/admin/events/${album.id}`);
  await expect(
    page.getByText("Your photos are being processed and appear here by themselves."),
  ).toBeVisible();
  await expect(page.getByText("No photos yet")).toHaveCount(0);
});

// Recorded while the ZIP files of an album with one photo waited for more uploads.
const waitingBuild =
  'event: download-status\ndata: {"debounceUntil":"2027-01-01T22:04:37.102Z","failureReason":null,"message":"Waiting for uploads to settle.","partCount":0,"photoCount":0,"processedPhotos":0,"quality":"DISPLAY","status":"DEBOUNCING","totalPhotos":1,"totalSizeBytes":null,"updatedAt":"2027-01-01T22:04:36.102Z","uploadProgress":0}\n\n';

// "Close" and "Cancel" did not say which one ends the build, and the section had two headings.
test("Canceling a ZIP build names both choices under one heading", async ({ page, album }) => {
  await page.route("**/download/status/stream?quality=DISPLAY", (route) =>
    route.fulfill({ contentType: "text/event-stream", body: waitingBuild }),
  );
  await page.goto(`${WEB}/admin/events/${album.id}`);
  const panel = page.getByTestId("download-panel-DISPLAY");
  await panel.getByRole("button", { name: "Cancel" }).click();

  const dialog = page.getByRole("alertdialog", { name: "Cancel this build?" });
  await dialog.getByRole("button", { name: "Keep building" }).click();
  await expect(dialog).toBeHidden();

  await panel.getByRole("button", { name: "Cancel" }).click();
  const [cancel] = await Promise.all([
    page.waitForRequest((request) => request.url().includes("/download/cancel")),
    dialog.getByRole("button", { name: "Cancel build" }).click(),
  ]);
  expect(cancel.method()).toBe("POST");
  await expect(page.getByRole("heading", { name: /^Download archive/ })).toHaveCount(1);
});

// Renaming or deleting about 1,000 selected photos failed, because one request cannot name that many.
test("The owner renames and deletes more photos than one request can name", async ({
  page,
  album,
}) => {
  test.setTimeout(60_000);
  await uploadAndProcessPhoto(await apiSignIn(), album);
  // The server skips the repeated photo's made-up IDs, as it does for photos another tab deleted.
  await page.route(`**/api/events/${album.id}`, async (route) => {
    const response = await route.fetch();
    const reading = await response.json();
    const [photo] = reading.photos;
    if (photo) {
      reading.photos = [
        photo,
        ...Array.from({ length: 1_049 }, () => ({
          ...photo,
          id: `c${randomBytes(12).toString("hex")}`,
        })),
      ];
    }
    await route.fulfill({ response, json: reading });
  });

  await page.goto(`${WEB}/admin/events/${album.id}`);
  await page.getByRole("button", { name: "Select", exact: true }).click();
  await page.getByRole("button", { name: "Select all" }).click();
  await page.getByRole("button", { name: "Set photographer" }).click();
  await page.getByPlaceholder("Name or leave blank to clear").fill("Hannah");
  await page.getByRole("button", { name: "Apply" }).click();
  await expect(page.getByText("1,050 photos updated")).toBeVisible();

  await page.getByRole("button", { name: "Select", exact: true }).click();
  await page.getByRole("button", { name: "Select all" }).click();
  await page.getByRole("button", { name: "Delete (1050)" }).click();
  await page.getByRole("button", { name: "Delete 1,050 photos" }).click();
  await expect(page.getByText("1,050 photos deleted")).toBeVisible();
  await expect(page.getByText("No photos yet — upload some to get started.")).toBeVisible();
});
