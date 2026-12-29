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
    const policy = async (slug: string, guest: string) => {
      const response = await fetch(`${API}/api/gallery/${slug}/upload/policy`, {
        headers: { Cookie: guest },
      });
      expect(response.status).toBe(200);
      return response.json();
    };
    expect(await policy(first.slug, cookie)).toEqual({ guestNameRequired: false });
    expect((await save(true)).status).toBe(200);
    expect(await policy(first.slug, cookie)).toEqual({ guestNameRequired: true });
    expect(await policy(second.slug, otherCookie)).toEqual({ guestNameRequired: false });
    expect((await fetch(`${API}/api/gallery/${first.slug}/upload/policy`)).status).toBe(401);
    expect(
      (
        await fetch(`${API}/api/gallery/${first.slug}/upload/policy`, {
          headers: { Cookie: otherCookie },
        })
      ).status,
    ).toBe(401);
    const rejected = await init(first.slug, cookie, "  ");
    expect(rejected.status).toBe(400);
    expect(await rejected.json()).toEqual({
      error: "A guest name is required",
      code: "GUEST_NAME_REQUIRED",
    });
    expect((await init(first.slug, cookie, "Alex")).status).toBe(200);
    expect((await init(second.slug, otherCookie, "")).status).toBe(200);
    expect((await save(false)).status).toBe(200);
    expect(await policy(first.slug, cookie)).toEqual({ guestNameRequired: false });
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

it("The guest name from the upload that finishes credits a retried photo", async () => {
  const admin = await signInAdmin();
  const event = await createEvent(admin, { password: "gallery-pass-123" });
  try {
    const cookie = await unlockGallery(event.slug, "gallery-pass-123");
    const bytes = readFileSync("tests/fixtures/media/parity.jpg");
    const file = {
      fileName: "parity.jpg",
      ext: "jpg",
      contentType: "image/jpeg",
      size: bytes.length,
      fileHash: createHash("sha256").update(bytes).digest("hex"),
    };
    const init = async (photographerName: string) => {
      const response = await fetch(`${API}/api/gallery/${event.slug}/upload/init`, {
        method: "POST",
        headers: { "Content-Type": "application/json", Cookie: cookie },
        body: JSON.stringify({ files: [file], photographerName }),
      });
      expect(response.status).toBe(200);
      return (await response.json()).photos[0];
    };
    const abandoned = await init("");
    const transferred = await init("Alex");
    const retried = await init("Another name");
    expect(retried.id).toBe(abandoned.id);
    expect(new URL(retried.uploadUrl).pathname).not.toBe(new URL(transferred.uploadUrl).pathname);
    expect(
      (
        await fetch(transferred.uploadUrl, {
          method: "PUT",
          headers: { "Content-Type": "image/jpeg" },
          body: bytes,
        })
      ).ok,
    ).toBe(true);
    const complete = await fetch(`${API}/api/gallery/${event.slug}/upload/complete`, {
      method: "POST",
      headers: { "Content-Type": "application/json", Cookie: cookie },
      body: JSON.stringify({
        photoIds: [retried.id],
        uploadTokens: { [retried.id]: transferred.uploadToken },
      }),
    });
    expect(complete.status).toBe(202);
    await expect
      .poll(
        async () => {
          const response = await fetch(`${API}/api/gallery/${event.slug}`, {
            headers: { Cookie: cookie },
          });
          return (await response.json()).photos.length;
        },
        { timeout: 20000 },
      )
      .toBe(1);
    const published = await fetch(`${API}/api/gallery/${event.slug}`, {
      headers: { Cookie: cookie },
    });
    expect((await published.json()).photos[0].photographerName).toBe("Alex");
    expect((await init("Another name")).duplicate).toBe(true);
    const gallery = await fetch(`${API}/api/gallery/${event.slug}`, {
      headers: { Cookie: cookie },
    });
    expect((await gallery.json()).photos[0].photographerName).toBe("Alex");
  } finally {
    await deleteEvent(admin, event.id);
  }
});
