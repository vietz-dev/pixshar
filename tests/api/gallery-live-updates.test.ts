import { describe, expect, it } from "vitest";
import {
  API,
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadAndProcessPhoto,
} from "./helpers.js";

async function nextEvent<T>(response: Response, name: string): Promise<T> {
  const reader = response.body!.getReader();
  const decoder = new TextDecoder();
  let pending = "";
  for (;;) {
    const chunk = await reader.read();
    if (chunk.done) throw new Error(`Photo stream closed before ${name}`);
    pending = (pending + decoder.decode(chunk.value, { stream: true })).replaceAll("\r\n", "\n");
    for (;;) {
      const end = pending.indexOf("\n\n");
      if (end < 0) break;
      const event = pending.slice(0, end);
      pending = pending.slice(end + 2);
      if (!event.split("\n").includes(`event: ${name}`)) continue;
      const data = event.split("\n").find((line) => line.startsWith("data: "));
      if (!data) throw new Error("Photo event has no data");
      return JSON.parse(data.slice(6)) as T;
    }
  }
}

describe("Approved Fly readiness: shared live photo notifications", () => {
  it("notifies two guest sessions when a processed photo appears", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { password: "gallery-password" });
    const controller = new AbortController();
    try {
      const guests = await Promise.all([
        unlockGallery(event.slug, "gallery-password"),
        unlockGallery(event.slug, "gallery-password"),
      ]);
      const streams = await Promise.all(
        guests.map((cookie) =>
          fetch(`${API}/api/gallery/${event.slug}/photos/stream`, {
            headers: { Cookie: cookie },
            signal: AbortSignal.any([controller.signal, AbortSignal.timeout(30_000)]),
          }),
        ),
      );
      for (const stream of streams) expect(stream.status).toBe(200);
      const updates = streams.map((stream) => nextEvent<{ id: string }>(stream, "photo-new"));
      const photo = await uploadAndProcessPhoto(admin, event);
      expect((await Promise.all(updates)).map(({ id }) => id)).toEqual([photo, photo]);
    } finally {
      controller.abort();
      await deleteEvent(admin, event.id);
    }
  }, 45_000);

  // Found in an end-to-end review: guests kept a deleted photo until they reloaded the page.
  it("tells a guest which photo the owner deleted", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { password: "gallery-password" });
    const controller = new AbortController();
    try {
      await uploadAndProcessPhoto(admin, event);
      const deleted = await uploadAndProcessPhoto(admin, event);
      const stream = await fetch(`${API}/api/gallery/${event.slug}/photos/stream`, {
        headers: { Cookie: await unlockGallery(event.slug, "gallery-password") },
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(15_000)]),
      });
      expect(stream.status).toBe(200);
      const update = nextEvent<{ ids: string[] }>(stream, "photo-removed");
      const response = await authedFetch(`/api/events/${event.id}/photos/${deleted}`, admin, {
        method: "DELETE",
      });
      expect(response.status).toBe(200);
      expect(await update).toEqual({ ids: [deleted] });
    } finally {
      controller.abort();
      await deleteEvent(admin, event.id);
    }
  }, 45_000);
});
