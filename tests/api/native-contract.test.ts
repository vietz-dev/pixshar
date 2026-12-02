import { afterAll, beforeAll, describe, expect, it } from "vitest";
import { createHash } from "node:crypto";
import {
  API,
  authedFetch,
  bluePng,
  createEvent,
  deleteEvent,
  signInAdmin,
  unlockGallery,
} from "./helpers.js";

describe("Native HTTP compatibility", () => {
  let cookie: string;
  let event: Awaited<ReturnType<typeof createEvent>>;
  let foreign: Awaited<ReturnType<typeof createEvent>>;

  beforeAll(async () => {
    cookie = await signInAdmin();
    event = await createEvent(cookie, { password: "contract-pass" });
    foreign = await createEvent(cookie, { password: "foreign-pass" });
  });

  afterAll(async () => {
    await Promise.all([event, foreign].filter(Boolean).map(({ id }) => deleteEvent(cookie, id)));
  });

  it("preserves structured unlock and create validation for public callers", async () => {
    const path = `${API}/api/gallery/${event.slug}/unlock`;
    const empty = await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: '{"password":""}',
    });
    expect(empty.status).toBe(400);
    expect(await empty.json()).toEqual({
      success: false,
      error: {
        name: "ZodError",
        issues: [
          {
            code: "too_small",
            minimum: 1,
            type: "string",
            inclusive: true,
            exact: false,
            message: "String must contain at least 1 character(s)",
            path: ["password"],
          },
        ],
      },
    });
    const plain = await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "text/plain" },
      body: '{"password":"contract-pass"}',
    });
    expect(plain.status).toBe(400);
    expect(plain.headers.getSetCookie()).toEqual([]);
    expect(await plain.json()).toMatchObject({
      error: {
        issues: [
          {
            code: "invalid_type",
            expected: "string",
            received: "undefined",
            message: "Required",
            path: ["password"],
          },
        ],
      },
    });
    const malformed = await fetch(path, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: "{",
    });
    expect(malformed.status).toBe(400);
    expect(await malformed.text()).toBe("Malformed JSON in request body");
    const invalid = await authedFetch("/api/events", cookie, {
      method: "POST",
      body: JSON.stringify({ slug: "*", name: "", description: null }),
    });
    expect(invalid.status).toBe(400);
    expect(await invalid.json()).toMatchObject({
      success: false,
      error: {
        name: "ZodError",
        issues: [
          { code: "too_small", path: ["name"] },
          { code: "invalid_string", path: ["slug"] },
          { code: "invalid_type", path: ["description"], received: "null" },
          { code: "invalid_type", path: ["password"], received: "undefined" },
        ],
      },
    });
  });

  it("keeps the web and API health public with security headers and the scrape private", async () => {
    for (const path of [
      "/health",
      "/api/health",
      "/metrics",
      "/metrics/",
      "/%6detrics",
      "/_workflow/resume",
      "/broadcasting/auth",
    ]) {
      const response = await fetch(`${API}${path}`);
      expect(response.status).toBe(path.endsWith("health") ? 200 : 404);
      expect(response.headers.get("x-frame-options")).toBe("DENY");
      expect(response.headers.get("x-content-type-options")).toBe("nosniff");
      expect(response.headers.get("referrer-policy")).toBe("strict-origin-when-cross-origin");
      expect(response.headers.get("permissions-policy")).toBe(
        "camera=(), microphone=(), geolocation=()",
      );
    }
    const unlock = `${API}/api/gallery/${event.slug}/unlock`;
    const spoofed = await fetch(unlock, {
      method: "POST",
      headers: { Origin: "https://example.invalid", "Content-Type": "application/json" },
      body: '{"password":"contract-pass"}',
    });
    expect(spoofed.status).toBe(403);
    const wrong = await fetch(unlock, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: '{"password":"wrong"}',
    });
    expect(wrong.status).toBe(401);
    expect(await unlockGallery(event.slug, "contract-pass")).toMatch(/^gallery_/);
    const operations = process.env.PIXSHAR_TEST_OPERATIONS;
    if (operations) {
      const scrape = await fetch(`${operations}/metrics`);
      expect(scrape.status).toBe(200);
      const metrics = await scrape.text();
      expect(metrics).toMatch(/pixshar_gallery_unlocks_total\{result="success"\} [1-9]/);
      expect(metrics).toMatch(/pixshar_gallery_unlocks_total\{result="failure"\} [1-9]/);
      expect(metrics).toContain(
        'pixshar_http_requests_total{method="POST",route="/api/gallery/{slug}/unlock",status_code="200"}',
      );
    }
  });

  it("rotates the gallery password and keeps previously issued gallery cookies valid", async () => {
    const existing = await unlockGallery(foreign.slug, "foreign-pass");
    const updated = await authedFetch(`/api/events/${foreign.id}/password`, cookie, {
      method: "PATCH",
      body: JSON.stringify({ password: "  Ｎew password  " }),
    });
    expect(updated.status).toBe(200);
    const detail = await authedFetch(`/api/events/${foreign.id}`, cookie);
    expect((await detail.json()).password).toBe("  Ｎew password  ");
    const old = await fetch(`${API}/api/gallery/${foreign.slug}/unlock`, {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: '{"password":"foreign-pass"}',
    });
    expect(old.status).toBe(401);
    expect(await unlockGallery(foreign.slug, "  New password  ")).toMatch(/^gallery_/);
    const retained = await fetch(`${API}/api/gallery/${foreign.slug}`, {
      headers: { Cookie: existing },
    });
    expect(retained.status).toBe(200);
  });

  it("rejects completion without an object, cross-event completion and oversized signed PUTs", async () => {
    const bytes = bluePng();
    const fileHash = createHash("sha256").update(bytes).digest("hex");
    const init = await authedFetch(`/api/upload/events/${event.id}/photos/init`, cookie, {
      method: "POST",
      body: JSON.stringify({
        files: [
          {
            fileHash,
            fileName: "credit.png",
            ext: "png",
            size: bytes.length,
            contentType: "image/png",
          },
        ],
      }),
    });
    expect(init.status).toBe(200);
    const {
      photos: [photo],
    } = (await init.json()) as { photos: { id: string; uploadUrl: string }[] };
    const complete = (id: string) =>
      authedFetch(`/api/upload/events/${id}/photos/complete`, cookie, {
        method: "POST",
        body: JSON.stringify({ photoIds: [photo.id] }),
      });
    expect((await complete(event.id)).status).toBe(409);
    expect((await complete(foreign.id)).status).toBe(404);
    const oversized = await fetch(photo.uploadUrl, {
      method: "PUT",
      headers: { "Content-Type": "image/png" },
      body: Buffer.concat([bytes, Buffer.of(0)]),
    });
    expect(oversized.ok).toBe(false);
  });
});
