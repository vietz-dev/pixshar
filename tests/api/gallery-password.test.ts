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

  it("closes an existing guest stream before delivering a photo after a password change", async () => {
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
      expect((await reader.read()).done).toBe(false);
      const changed = await authedFetch(`/api/events/${event.id}/password`, admin, {
        method: "PATCH",
        body: JSON.stringify({ password: "new-gallery-password" }),
      });
      expect(changed.status).toBe(200);
      await uploadAndProcessPhoto(admin, event);
      expect((await reader.read()).done).toBe(true);
    } finally {
      controller.abort();
      await deleteEvent(admin, event.id);
    }
  }, 35_000);
});
