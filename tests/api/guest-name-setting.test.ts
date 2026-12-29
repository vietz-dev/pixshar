import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import {
  API,
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
} from "./helpers.js";

it("Owner choice requires a nonblank guest name only for the selected gallery", async () => {
  const admin = await signInAdmin();
  const first = await createEvent(admin, { password: "gallery-pass-123" });
  const second = await createEvent(admin, { password: "gallery-pass-123" });
  try {
    const cookie = await unlockGallery(first.slug, "gallery-pass-123");
    const otherCookie = await unlockGallery(second.slug, "gallery-pass-123");
    const bytes = readFileSync("tests/fixtures/media/parity.jpg");
    const file = {
      fileName: "parity.jpg",
      ext: "jpg",
      contentType: "image/jpeg",
      size: bytes.length,
      fileHash: createHash("sha256").update(bytes).digest("hex"),
    };
    const init = (slug: string, guest: string, photographerName: string) =>
      fetch(`${API}/api/gallery/${slug}/upload/init`, {
        method: "POST",
        headers: { "Content-Type": "application/json", Cookie: guest },
        body: JSON.stringify({ files: [file], photographerName }),
      });
    const save = (value: boolean) =>
      authedFetch(`/api/events/${first.id}`, admin, {
        method: "PATCH",
        body: JSON.stringify({ guestNameRequired: value }),
      });
    expect((await save(true)).status).toBe(200);
    const rejected = await init(first.slug, cookie, "  ");
    expect(rejected.status).toBe(400);
    expect(await rejected.json()).toEqual({
      error: "A guest name is required",
      code: "GUEST_NAME_REQUIRED",
    });
    expect((await init(first.slug, cookie, "Alex")).status).toBe(200);
    expect((await init(second.slug, otherCookie, "")).status).toBe(200);
    expect((await save(false)).status).toBe(200);
    expect((await init(first.slug, cookie, "")).status).toBe(200);
    expect(
      (
        await fetch(`${API}/api/events/${first.id}`, {
          method: "PATCH",
          headers: { "Content-Type": "application/json", Cookie: cookie },
          body: JSON.stringify({ guestNameRequired: true }),
        })
      ).status,
    ).toBe(401);
  } finally {
    await deleteEvent(admin, first.id);
    await deleteEvent(admin, second.id);
  }
});
