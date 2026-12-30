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

describe("Approved Fly readiness: changing a gallery password", () => {
  it("revokes the old guest session and accepts the new password", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { password: "old-gallery-password" });
    try {
      const oldCookie = await unlockGallery(event.slug, "old-gallery-password");
      const gallery = () =>
        fetch(`${API}/api/gallery/${event.slug}`, { headers: { Cookie: oldCookie } });
      expect((await gallery()).status).toBe(200);

      const changed = await authedFetch(`/api/events/${event.id}/password`, admin, {
        method: "PATCH",
        body: JSON.stringify({ password: "new-gallery-password" }),
      });
      expect(changed.status).toBe(200);
      expect((await gallery()).status).toBe(401);

      const newCookie = await unlockGallery(event.slug, "new-gallery-password");
      const current = await fetch(`${API}/api/gallery/${event.slug}`, {
        headers: { Cookie: newCookie },
      });
      expect(current.status).toBe(200);
    } finally {
      await deleteEvent(admin, event.id);
    }
  });

  it("closes both guest streams after a password change before delivering another photo", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { password: "old-gallery-password" });
    const controller = new AbortController();
    try {
      const cookie = await unlockGallery(event.slug, "old-gallery-password");
      const stream = await fetch(`${API}/api/gallery/${event.slug}/photos/stream`, {
        headers: { Cookie: cookie },
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(25_000)]),
      });
      expect(stream.status).toBe(200);
      const reader = stream.body!.getReader();
      const photoDecoder = new TextDecoder();
      let initialPhotoStream = "";
      while (
        !initialPhotoStream.includes("event: photo-status") ||
        !initialPhotoStream
          .slice(initialPhotoStream.indexOf("event: photo-status"))
          .includes("\n\n")
      ) {
        const chunk = await reader.read();
        if (chunk.done) throw new Error("Photo stream closed before its initial status");
        initialPhotoStream += photoDecoder.decode(chunk.value, { stream: true });
      }
      const archive = await fetch(`${API}/api/gallery/${event.slug}/download/stream`, {
        headers: { Cookie: cookie },
        signal: AbortSignal.any([controller.signal, AbortSignal.timeout(25_000)]),
      });
      expect(archive.status).toBe(200);
      const archiveReader = archive.body!.getReader();
      const decoder = new TextDecoder();
      let initial = "";
      while (
        !initial.includes("event: download-status") ||
        !initial.slice(initial.indexOf("event: download-status")).includes("\n\n")
      ) {
        const chunk = await archiveReader.read();
        if (chunk.done) throw new Error("Archive stream closed before its initial status");
        initial += decoder.decode(chunk.value, { stream: true });
      }
      const changed = await authedFetch(`/api/events/${event.id}/password`, admin, {
        method: "PATCH",
        body: JSON.stringify({ password: "new-gallery-password" }),
      });
      expect(changed.status).toBe(200);
      await uploadAndProcessPhoto(admin, event);
      let remainingPhoto = initialPhotoStream.slice(
        initialPhotoStream.indexOf("\n\n", initialPhotoStream.indexOf("event: photo-status")) + 2,
      );
      while (true) {
        const next = await reader.read();
        if (next.done) break;
        remainingPhoto += photoDecoder.decode(next.value, { stream: true });
      }
      const remainingEvents = remainingPhoto.split(/\r?\n\r?\n/);
      for (const frame of remainingEvents) {
        expect(frame).not.toMatch(/^event: photo-(new|status)\s*$/m);
      }
      const archiveEnd = await archiveReader.read();
      expect(archiveEnd.done).toBe(true);
    } finally {
      controller.abort();
      await deleteEvent(admin, event.id);
    }
  }, 35_000);
});
