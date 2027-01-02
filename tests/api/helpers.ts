import { readFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { S3Client } from "@aws-sdk/client-s3";

export const API = process.env.PIXSHAR_TEST_API ?? "http://pixshar.localhost:8080";
export const ADMIN_EMAIL = process.env.PIXSHAR_TEST_ADMIN_EMAIL ?? "admin@example.com";
export const ADMIN_PASSWORD = process.env.PIXSHAR_TEST_ADMIN_PASSWORD ?? "changeme";

export const ORIGIN_HEADERS = {
  "Content-Type": "application/json",
  Origin: process.env.PIXSHAR_TEST_WEB ?? "http://pixshar.localhost:8080",
};

// globalSetup writes a single admin session here; each test file reads it.
export const ADMIN_COOKIE_PATH = process.env.PIXSHAR_TEST_COOKIE_FILE!;

// ─────────────────────────────────────────────────────────────────────────────
// Session
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Returns the admin session cookie.
 * Reads from the cache written by globalSetup (avoids BetterAuth rate limits).
 * Falls back to a fresh sign-in if the cache file is missing.
 */
export async function signInAdmin(): Promise<string> {
  try {
    const cached = readFileSync(ADMIN_COOKIE_PATH, "utf-8").trim();
    if (cached) return cached;
  } catch {
    // cache miss — sign in fresh
  }

  const res = await fetch(`${API}/api/auth/sign-in/email`, {
    method: "POST",
    headers: ORIGIN_HEADERS,
    body: JSON.stringify({ email: ADMIN_EMAIL, password: ADMIN_PASSWORD }),
  });
  if (!res.ok) throw new Error(`Admin sign-in failed: ${res.status}`);

  const cookies = res.headers
    .getSetCookie()
    .map((c) => c.split(";")[0])
    .join("; ");
  if (!cookies) throw new Error("No session cookie returned");
  return cookies;
}

/** Performs an authenticated request against the API. */
export function authedFetch(
  path: string,
  cookie: string,
  init: RequestInit = {},
): Promise<Response> {
  return fetch(`${API}${path}`, {
    ...init,
    headers: {
      "Content-Type": "application/json",
      Cookie: cookie,
      ...(init.headers as Record<string, string>),
    },
  });
}

// ─────────────────────────────────────────────────────────────────────────────
// Factories
// ─────────────────────────────────────────────────────────────────────────────

let counter = 0;
/** Generates a unique slug safe for use as an event identifier in tests. */
export function uniqueSlug(prefix = "test"): string {
  counter += 1;
  return `${prefix}-${Date.now()}-${counter}`;
}

export interface TestEvent {
  id: string;
  slug: string;
  name: string;
}

/** Creates a test event via the API and returns its record. */
export async function createEvent(
  cookie: string,
  overrides: Partial<{ name: string; slug: string; description: string; password: string }> = {},
): Promise<TestEvent> {
  const slug = overrides.slug ?? uniqueSlug("evt");
  const body: Record<string, string> = {
    name: overrides.name ?? `Test Event ${slug}`,
    slug,
    password: overrides.password ?? "gallery-pass",
  };
  if (overrides.description !== undefined) body.description = overrides.description;

  const res = await authedFetch("/api/events", cookie, {
    method: "POST",
    body: JSON.stringify(body),
  });
  if (!res.ok) {
    const text = await res.text();
    throw new Error(`createEvent failed ${res.status}: ${text}`);
  }
  // API returns the event object directly (not wrapped in { event: ... })
  return res.json() as Promise<TestEvent>;
}

/** Deletes a test event by ID. Silently ignores 404. */
export async function deleteEvent(cookie: string, id: string): Promise<void> {
  const res = await authedFetch(`/api/events/${id}`, cookie, { method: "DELETE" });
  if (!res.ok && res.status !== 404) {
    console.warn(`deleteEvent(${id}) failed: ${res.status}`);
  }
}

/** Gets a gallery session cookie for a given slug + password. */
export async function unlockGallery(slug: string, password: string): Promise<string> {
  const res = await fetch(`${API}/api/gallery/${slug}/unlock`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ password }),
  });
  if (!res.ok) {
    const body = await res.text();
    throw new Error(`unlockGallery failed ${res.status}: ${body}`);
  }
  const galleryCookie = res.headers
    .getSetCookie()
    .map((c) => c.split(";")[0])
    .join("; ");
  return galleryCookie;
}

// ─────────────────────────────────────────────────────────────────────────────
// Photo upload + processing (drives the real image-processor + download jobs)
// ─────────────────────────────────────────────────────────────────────────────

export const testS3 = new S3Client({
  endpoint: process.env.PIXSHAR_TEST_S3_ENDPOINT ?? "http://localhost:9000",
  region: process.env.PIXSHAR_TEST_S3_REGION ?? "us-east-1",
  credentials: {
    accessKeyId: process.env.PIXSHAR_TEST_S3_ACCESS_KEY ?? "minioadmin",
    secretAccessKey: process.env.PIXSHAR_TEST_S3_SECRET_KEY ?? "minioadmin",
  },
  forcePathStyle: true,
});
export const S3_BUCKET = process.env.PIXSHAR_TEST_S3_BUCKET ?? "pixshar";

export async function uploadSigned(
  url: string,
  bytes: Buffer,
  contentType = "image/png",
): Promise<void> {
  const put = await fetch(url, {
    method: "PUT",
    headers: { "Content-Type": contentType },
    body: bytes,
  });
  if (!put.ok) throw new Error(`Signed upload failed ${put.status}: ${await put.text()}`);
}

/** The file name a browser saves this signed download under. */
export function attachmentName(response: Response): string {
  const header = response.headers.get("content-disposition") ?? "";
  const match = header.match(/^attachment; filename(?:\*=utf-8''(.+)|="(.+)"|=([^" ]+))$/);
  if (!match) throw new Error(`No attachment name in: ${header}`);
  return match[1] ? decodeURIComponent(match[1]) : (match[2] ?? match[3]);
}

/** Valid 1×1 blue-pixel PNG — with verified PNG chunk CRCs. */
export function bluePng(): Buffer {
  return Buffer.from(
    "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAIAAACQd1PeAAAADElEQVR4nGPgyDgEAAGuATPf3v73AAAAAElFTkSuQmCC",
    "base64",
  );
}

/**
 * Polls GET /api/upload/events/:id/photos/status until all pending work drains.
 * Throws on failure or timeout.
 */
export async function waitUntilProcessed(
  cookie: string,
  eventId: string,
  timeoutMs = 90_000,
): Promise<void> {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    const res = await authedFetch(`/api/upload/events/${eventId}/photos/status`, cookie);
    const body = (await res.json()) as { pending: number; failed: number; total: number };
    if (body.total > 0 && body.pending === 0) {
      if (body.failed > 0) throw new Error(`${body.failed} photo(s) failed processing`);
      return;
    }
    await new Promise((r) => setTimeout(r, 2_000));
  }
  throw new Error(`Timed out after ${timeoutMs}ms waiting for image processing`);
}

/**
 * Uploads one admin photo to an event and waits until it is PROCESSED (so both
 * its display and original S3 objects exist). Returns the created photo id.
 * Each call uses distinct bytes so the fileHash is unique per event.
 */
let photoSeed = 0;
export async function uploadAndProcessPhoto(cookie: string, event: TestEvent): Promise<string> {
  // Make the bytes unique so the dedup constraint (eventId, fileHash) never trips.
  const base = bluePng();
  const bytes = Buffer.concat([base, Buffer.from(`pixshar-${Date.now()}-${photoSeed++}`)]);
  const fileHash = createHash("sha256").update(bytes).digest("hex");

  const initRes = await authedFetch(`/api/upload/events/${event.id}/photos/init`, cookie, {
    method: "POST",
    body: JSON.stringify({
      files: [
        {
          fileName: "dl-variant.png",
          ext: "png",
          contentType: "image/png",
          size: bytes.length,
          fileHash,
        },
      ],
    }),
  });
  if (!initRes.ok) throw new Error(`upload init failed ${initRes.status}: ${await initRes.text()}`);
  const { photos } = (await initRes.json()) as { photos: Array<{ id: string; uploadUrl: string }> };
  const photoId = photos[0].id;

  await uploadSigned(photos[0].uploadUrl, bytes);

  const completeRes = await authedFetch(`/api/upload/events/${event.id}/photos/complete`, cookie, {
    method: "POST",
    body: JSON.stringify({ photoIds: [photoId] }),
  });
  if (completeRes.status !== 202) {
    throw new Error(`upload complete failed ${completeRes.status}: ${await completeRes.text()}`);
  }

  await waitUntilProcessed(cookie, event.id);
  return photoId;
}
