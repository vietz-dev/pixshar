import assert from "node:assert/strict";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { setTimeout as sleep } from "node:timers/promises";

const origin = process.env.PIXSHAR_TEST_API;
assert(origin, "Set PIXSHAR_TEST_API to the disposable fixture origin");
const credentials = { email: "admin@example.com", password: "changeme" };
const fixture = {
  slug: "pixshar-comparison",
  name: "Pixshar Comparison",
  description: "Synthetic orientation and format fixtures",
  password: "gallery-fixture",
};
const files = [
  ["exif-6.jpg", "image/jpeg", "JPEG · Rotation"],
  ["exif-2.jpg", "image/jpeg", "JPEG · Reflection"],
  ["parity.png", "image/png", "PNG"],
  ["parity.webp", "image/webp", "WebP"],
  ["exif-6.heic", "image/heic", "HEIF · Rotation"],
];

async function request(path, { method = "GET", cookie, data } = {}) {
  const response = await fetch(origin + path, {
    method,
    headers: {
      ...(cookie && { Cookie: cookie }),
      ...(data && { "Content-Type": "application/json", Origin: origin }),
    },
    ...(data && { body: JSON.stringify(data) }),
  });
  const result = await response.text();
  assert(response.ok, `${method} ${path}: ${response.status} ${result}`);
  return {
    result: JSON.parse(result),
    cookie: response.headers
      .getSetCookie()
      .map((line) => line.split(";")[0])
      .join("; "),
  };
}

const { cookie: admin } = await request("/api/auth/sign-in/email", {
  method: "POST",
  data: credentials,
});
const { result: events } = await request("/api/events", { cookie: admin });
let event = events.find(({ slug }) => slug === fixture.slug);
if (!event) {
  ({ result: event } = await request("/api/events", {
    method: "POST",
    cookie: admin,
    data: fixture,
  }));
}
const upload = `/api/upload/events/${event.id}/photos`;
for (const [fileName, contentType, photographerName] of files) {
  const bytes = await readFile(new URL(`../../tests/fixtures/media/${fileName}`, import.meta.url));
  const fileHash = createHash("sha256").update(bytes).digest("hex");
  const { result } = await request(upload + "/init", {
    method: "POST",
    cookie: admin,
    data: {
      photographerName,
      files: [
        { fileName, ext: fileName.split(".").at(-1), contentType, size: bytes.length, fileHash },
      ],
    },
  });
  const [photo] = result.photos;
  if (photo.duplicate) continue;
  const put = await fetch(photo.uploadUrl, {
    method: "PUT",
    headers: { "Content-Type": contentType },
    body: bytes,
  });
  assert(put.ok, `S3 PUT ${fileName}: ${put.status} ${await put.text()}`);
  await request(upload + "/complete", {
    method: "POST",
    cookie: admin,
    data: { photoIds: [photo.id] },
  });
}
for (let attempt = 0; attempt < 30; attempt++) {
  const { result } = await request(upload + "/status", { cookie: admin });
  assert.equal(result.failed, 0, "Fixture contained a failed photo");
  if (result.pending === 0) break;
  assert(attempt < 29, "Photo queue did not drain");
  await sleep(1000);
}
const gallery = `/api/gallery/${fixture.slug}`;
const { cookie: guest } = await request(gallery + "/unlock", {
  method: "POST",
  data: { password: fixture.password },
});
const { result: view } = await request(gallery, { cookie: guest });
assert.equal(view.photos.length, files.length);
for (const photo of view.photos) {
  for (const url of [photo.thumbUrl, photo.displayUrl]) {
    const response = await fetch(url);
    assert(response.ok);
    const bytes = new Uint8Array(await response.arrayBuffer());
    assert.deepEqual(Array.from(bytes.subarray(0, 3)), [255, 216, 255]);
  }
}
console.log(
  JSON.stringify({
    admin: `${origin}/admin/events/${event.id}`,
    gallery: `${origin}/gallery/${fixture.slug}`,
  }),
);
