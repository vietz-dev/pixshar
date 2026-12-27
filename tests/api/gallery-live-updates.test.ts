import { describe, expect, it } from "vitest";
import {
  API,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
  uploadAndProcessPhoto,
} from "./helpers.js";

async function nextPhoto(response: Response): Promise<string> {
  const reader = response.body!.getReader();
  const decoder = new TextDecoder();
  let pending = "";
  for (;;) {
    const chunk = await reader.read();
    if (chunk.done) throw new Error("Photo stream closed before the update");
    pending = (pending + decoder.decode(chunk.value, { stream: true })).replaceAll("\r\n", "\n");
    for (;;) {
      const end = pending.indexOf("\n\n");
      if (end < 0) break;
      const event = pending.slice(0, end);
      pending = pending.slice(end + 2);
      if (!event.includes("event: photo-new")) continue;
      const data = event.split("\n").find((line) => line.startsWith("data: "));
      if (!data) throw new Error("Photo event has no data");
      return (JSON.parse(data.slice(6)) as { id: string }).id;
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
      const updates = streams.map(nextPhoto);
      const photo = await uploadAndProcessPhoto(admin, event);
      expect(await Promise.all(updates)).toEqual([photo, photo]);
    } finally {
      controller.abort();
      await deleteEvent(admin, event.id);
    }
  }, 45_000);
});
