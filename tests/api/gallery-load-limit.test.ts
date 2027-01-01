import { expect, it } from "vitest";
import { API, createEvent, deleteEvent, signInAdmin, unlockGallery } from "./helpers.js";

// Guests on one venue network share an address. Whoever its load limit refuses has to learn when to come back.
it("tells a guest refused by the gallery load limit when to try again", async () => {
  const admin = await signInAdmin();
  const event = await createEvent(admin, { name: "Hannah and Jonas", password: "summer-wedding" });
  try {
    const cookie = await unlockGallery(event.slug, "summer-wedding");
    const loads = await Promise.all(
      Array.from({ length: 121 }, async () => {
        const response = await fetch(`${API}/api/gallery/${event.slug}`, {
          headers: { Cookie: cookie },
        });
        await response.arrayBuffer();
        return response;
      }),
    );
    const refused = loads.filter(({ status }) => status !== 200);
    expect(refused.map(({ status }) => status)).toEqual([429]);
    const seconds = Number(refused[0].headers.get("Retry-After"));
    expect(seconds).toBeGreaterThanOrEqual(1);
    expect(seconds).toBeLessThanOrEqual(60);
  } finally {
    await deleteEvent(admin, event.id);
  }
});
