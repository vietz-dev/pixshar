import { createHash, randomBytes } from "node:crypto";
import { readFile } from "node:fs/promises";
import { setTimeout as delay } from "node:timers/promises";

const base = new URL(process.env.FLY_SMOKE_URL || "");
if (
  base.protocol !== "https:" &&
  !(base.protocol === "http:" && base.hostname.endsWith(".localhost"))
) {
  throw new Error("Smoke URL must use HTTPS, except for an isolated localhost fixture");
}
if (base.username || base.password || base.pathname !== "/" || base.search || base.hash) {
  throw new Error("Smoke URL must be an origin without credentials, path, query, or fragment");
}
const email = process.env.FLY_SMOKE_ADMIN_EMAIL;
const password = process.env.FLY_SMOKE_ADMIN_PASSWORD;
if (!email || !password) throw new Error("Smoke administrator credentials are required");
const origin = base.origin;
const slug = `ci-smoke-${randomBytes(12).toString("hex")}`;
const galleryPassword = randomBytes(24).toString("hex");
let adminCookie = "";
let eventId = "";

async function request(path, { cookie, json, ...options } = {}) {
  const headers = { Origin: origin, ...options.headers };
  if (cookie) headers.Cookie = cookie;
  if (json !== undefined) headers["Content-Type"] = "application/json";
  return fetch(new URL(path, origin), {
    ...options,
    headers,
    body: json === undefined ? options.body : JSON.stringify(json),
    redirect: "error",
  });
}

function requireStatus(response, expected, operation) {
  if (!expected.includes(response.status)) {
    throw new Error(`${operation} returned ${response.status}, expected ${expected.join(" or ")}`);
  }
  return response;
}

function cookies(response) {
  const result = response.headers
    .getSetCookie()
    .map((part) => part.split(";")[0])
    .join("; ");
  if (!result) throw new Error("Sign-in returned no session cookie");
  return result;
}

async function signedRequest(value, options, operation) {
  let url;
  try {
    url = new URL(value);
  } catch {
    throw new Error(`${operation} URL is invalid`);
  }
  const localFixture = base.protocol === "http:" && base.hostname.endsWith(".localhost");
  if (
    url.protocol !== "https:" &&
    !(localFixture && url.protocol === "http:" && url.hostname.endsWith(".localhost"))
  ) {
    throw new Error(`${operation} URL is not HTTPS`);
  }
  try {
    return await fetch(url, { ...options, redirect: "error" });
  } catch {
    throw new Error(`${operation} request failed`);
  }
}

async function until(description, action) {
  const deadline = Date.now() + 120_000;
  while (Date.now() < deadline) {
    if (await action()) return;
    await delay(2_000);
  }
  throw new Error(`Timed out waiting for ${description}`);
}

try {
  requireStatus(await request("/up"), [200], "Health check");
  const login = requireStatus(
    await request("/api/auth/sign-in/email", { method: "POST", json: { email, password } }),
    [200],
    "Administrator sign-in",
  );
  adminCookie = cookies(login);
  const created = requireStatus(
    await request("/api/events", {
      method: "POST",
      cookie: adminCookie,
      json: { name: "Deployment smoke check", slug, password: galleryPassword },
    }),
    [200, 201],
    "Create disposable gallery",
  );
  const event = await created.json();
  eventId = event.id;
  if (!eventId || event.slug !== slug) throw new Error("Create returned an unexpected gallery");

  requireStatus(await request(`/api/gallery/${slug}/download`), [401], "Private gallery guard");
  const unlocked = requireStatus(
    await request(`/api/gallery/${slug}/unlock`, {
      method: "POST",
      json: { password: galleryPassword },
    }),
    [200],
    "Unlock disposable gallery",
  );
  const galleryCookie = cookies(unlocked);
  const bytes = await readFile(new URL("../tests/fixtures/media/parity.jpg", import.meta.url));
  const fileHash = createHash("sha256").update(bytes).digest("hex");
  const initialized = requireStatus(
    await request(`/api/upload/events/${eventId}/photos/init`, {
      method: "POST",
      cookie: adminCookie,
      json: {
        files: [
          {
            fileName: "smoke.jpg",
            ext: "jpg",
            contentType: "image/jpeg",
            size: bytes.length,
            fileHash,
          },
        ],
      },
    }),
    [200],
    "Initialize photo upload",
  );
  const { photos } = await initialized.json();
  if (photos?.length !== 1 || !photos[0].id || !photos[0].uploadUrl)
    throw new Error("Upload initialization was incomplete");
  requireStatus(
    await signedRequest(
      photos[0].uploadUrl,
      {
        method: "PUT",
        headers: { "Content-Type": "image/jpeg" },
        body: bytes,
      },
      "Signed photo upload",
    ),
    [200, 201],
    "Signed photo upload",
  );
  requireStatus(
    await request(`/api/upload/events/${eventId}/photos/complete`, {
      method: "POST",
      cookie: adminCookie,
      json: { photoIds: [photos[0].id] },
    }),
    [202],
    "Complete photo upload",
  );
  await until("photo processing", async () => {
    const response = requireStatus(
      await request(`/api/upload/events/${eventId}/photos/status`, { cookie: adminCookie }),
      [200],
      "Photo status",
    );
    const status = await response.json();
    if (status.failed) throw new Error("Photo processing failed");
    return status.total > 0 && status.pending === 0;
  });
  requireStatus(
    await request(`/api/events/${eventId}/download/build-now?quality=DISPLAY`, {
      method: "POST",
      cookie: adminCookie,
    }),
    [200, 202],
    "Queue archive",
  );
  let archiveURL;
  await until("archive processing", async () => {
    const response = requireStatus(
      await request(`/api/gallery/${slug}/download`, { cookie: galleryCookie }),
      [200],
      "Gallery archive",
    );
    const body = await response.json();
    const display = body.variants?.DISPLAY;
    if (display?.status === "FAILED") throw new Error("Archive processing failed");
    archiveURL = display?.status === "READY" && display.parts?.[0]?.url;
    return Boolean(archiveURL);
  });
  const download = requireStatus(
    await signedRequest(archiveURL, {}, "Signed archive download"),
    [200],
    "Signed archive download",
  );
  const data = Buffer.from(await download.arrayBuffer());
  if (data.length < 30 || data.readUInt32LE(0) !== 0x04034b50 || data.readUInt16LE(8) !== 0)
    throw new Error("Archive download has no stored ZIP entry");
  const nameLength = data.readUInt16LE(26);
  const extraLength = data.readUInt16LE(28);
  const contentStart = 30 + nameLength + extraLength;
  const name = data.subarray(30, 30 + nameLength).toString();
  if (
    !name.endsWith(".jpg") ||
    contentStart + 2 > data.length ||
    data[contentStart] !== 0xff ||
    data[contentStart + 1] !== 0xd8
  )
    throw new Error("Archive does not contain a JPEG photo");
} finally {
  if (eventId && adminCookie) {
    const removed = await request(`/api/events/${eventId}`, {
      method: "DELETE",
      cookie: adminCookie,
    });
    requireStatus(removed, [200, 204, 404], "Delete disposable gallery");
  }
}
console.log(
  "Health, private gallery, signed upload, worker processing, archive download and cleanup passed",
);
