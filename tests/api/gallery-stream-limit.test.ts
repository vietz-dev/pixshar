import { describe, expect, it } from "vitest";
import { API, createEvent, deleteEvent, signInAdmin, unlockGallery } from "./helpers.js";

describe("Approved Fly readiness: per-guest live connection limit", () => {
  it("rejects excess streams for one guest without blocking another guest", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { password: "gallery-password" });
    const controllers: AbortController[] = [];
    const responses: Response[] = [];
    try {
      const first = await unlockGallery(event.slug, "gallery-password");
      const second = await unlockGallery(event.slug, "gallery-password");
      for (let i = 0; i < 6; i++) {
        expect(
          (
            await fetch(`${API}/api/gallery/${event.slug}/photos/stream`, {
              method: "HEAD",
              headers: { Cookie: first },
            })
          ).status,
        ).toBe(200);
      }
      const open = async (cookie: string) => {
        const controller = new AbortController();
        controllers.push(controller);
        const response = await fetch(`${API}/api/gallery/${event.slug}/photos/stream`, {
          headers: { Cookie: cookie },
          signal: controller.signal,
        });
        responses.push(response);
        return response;
      };
      for (let i = 0; i < 4; i++) expect((await open(first)).status).toBe(200);
      expect((await open(first)).status).toBe(429);
      expect((await open(second)).status).toBe(200);
    } finally {
      try {
        await Promise.all(responses.map((response) => response.body?.cancel()));
      } finally {
        for (const controller of controllers) controller.abort();
        await deleteEvent(admin, event.id);
      }
    }
  });
});
