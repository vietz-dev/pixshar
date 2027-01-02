import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { expect, it } from "vitest";
import {
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  uploadSigned,
  waitUntilProcessed,
} from "./helpers.js";

// The owner album response must not expose the worker's queue timestamp.
it("lists an uploaded photo without its internal queue timestamp", async () => {
  const owner = await signInAdmin();
  const event = await createEvent(owner);
  try {
    const jpeg = await readFile("tests/fixtures/media/parity.jpg");
    const uploads = `/api/upload/events/${event.id}/photos`;
    const init = await authedFetch(`${uploads}/init`, owner, {
      method: "POST",
      body: JSON.stringify({
        files: [
          {
            fileName: "IMG_0042.jpg",
            ext: "jpg",
            contentType: "image/jpeg",
            size: jpeg.length,
            fileHash: createHash("sha256").update(jpeg).digest("hex"),
          },
        ],
      }),
    });
    expect(init.status).toBe(200);
    const {
      photos: [{ id, uploadUrl }],
    } = (await init.json()) as {
      photos: [{ id: string; uploadUrl: string }];
    };
    await uploadSigned(uploadUrl, jpeg, "image/jpeg");
    const completed = await authedFetch(`${uploads}/complete`, owner, {
      method: "POST",
      body: JSON.stringify({ photoIds: [id] }),
    });
    expect(completed.status).toBe(202);
    await waitUntilProcessed(owner, event.id, 20_000);

    const response = await authedFetch(`/api/events/${event.id}`, owner);
    expect(response.status).toBe(200);
    const { photos } = (await response.json()) as { photos: { id: string }[] };
    expect(photos.map((photo) => photo.id)).toEqual([id]);
    expect(photos[0]).not.toHaveProperty("native_queue_entered_at");
  } finally {
    await deleteEvent(owner, event.id);
  }
});
