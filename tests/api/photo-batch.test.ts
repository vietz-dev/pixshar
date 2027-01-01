import { randomBytes } from "node:crypto";
import { expect, it } from "vitest";
import { authedFetch, createEvent, deleteEvent, signInAdmin } from "./helpers.js";

// The API takes 1,000 photos per request, but renaming or deleting that many answered 413.
it("renames and deletes a selection of 1,000 photos, skipping those already gone", async () => {
  const owner = await signInAdmin();
  const event = await createEvent(owner, { name: "Hannah and Jonas" });
  try {
    const init = await authedFetch(`/api/upload/events/${event.id}/photos/init`, owner, {
      method: "POST",
      body: JSON.stringify({
        files: Array.from({ length: 200 }, (_, index) => ({
          fileName: `DSC_${index}.jpg`,
          ext: "jpg",
          contentType: "image/jpeg",
          size: 4_200_000,
          fileHash: index.toString(16).padStart(64, "0"),
        })),
      }),
    });
    expect(init.status).toBe(200);
    const { photos } = (await init.json()) as { photos: { id: string }[] };
    const gone = Array.from({ length: 800 }, () => `c${randomBytes(12).toString("hex")}`);
    const photoIds = [...photos.map(({ id }) => id), ...gone];

    const change = async (method: string, body: object) => {
      const response = await authedFetch(`/api/events/${event.id}/photos`, owner, {
        method,
        body: JSON.stringify(body),
      });
      return { status: response.status, body: await response.json() };
    };
    expect(await change("PATCH", { photoIds, photographerName: "Hannah" })).toMatchObject({
      status: 200,
      body: { updated: 200 },
    });
    expect(await change("DELETE", { photoIds })).toMatchObject({
      status: 200,
      body: { deleted: 200 },
    });
  } finally {
    await deleteEvent(owner, event.id);
  }
});
