import assert from "node:assert/strict";
import { execFileSync } from "node:child_process";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { setTimeout as sleep } from "node:timers/promises";
import { PutObjectCommand, S3Client } from "@aws-sdk/client-s3";

const container = process.argv[2];
const origin = new URL(process.env.PIXSHAR_TEST_API ?? "");
const database = new URL(process.env.DATABASE_URL ?? "");
const endpoint = new URL(process.env.S3_ENDPOINT ?? "");
const bucket = process.env.S3_BUCKET;
assert.match(container, /^pixshar-upload-fix-[a-z0-9-]+-postgres-1$/);
assert(["localhost", "127.0.0.1"].includes(origin.hostname));
assert(["localhost", "127.0.0.1"].includes(endpoint.hostname));
assert.equal(database.pathname, "/pixshar");
const docker = (...args) => execFileSync("docker", args, { encoding: "utf8" }).trim();
assert.equal(docker("port", container, "5432/tcp"), `127.0.0.1:${database.port}`);
assert.equal(docker("port", container.replace("-postgres-", "-minio-"), "9000/tcp"), `127.0.0.1:${endpoint.port}`);
const sql = (statement) =>
  docker("exec", container, "psql", "-v", "ON_ERROR_STOP=1", "-U", "pixshar", "-d", "pixshar", "-Atc", statement);

const s3 = new S3Client({
  endpoint: endpoint.href,
  region: process.env.S3_REGION,
  forcePathStyle: true,
  credentials: {
    accessKeyId: process.env.S3_ACCESS_KEY,
    secretAccessKey: process.env.S3_SECRET_KEY,
  },
});
const bytes = await readFile(new URL("../../tests/fixtures/media/parity.png", import.meta.url));
const otherBytes = Buffer.from(bytes);
otherBytes[otherBytes.length - 1] ^= 1;
const sha = (data) => createHash("sha256").update(data).digest("hex");
const file = (data) => ({
  fileName: "synthetic.png",
  ext: "png",
  contentType: "image/png",
  size: data.length,
  fileHash: sha(data),
});
const quote = (id) => {
  assert.match(id, /^[a-zA-Z0-9_-]+$/);
  return `'${id}'`;
};
const objectPath = (upload) => decodeURIComponent(new URL(upload.uploadUrl).pathname).slice(bucket.length + 2);
const password = "upload-regression";
const events = [];

async function request(path, { method = "GET", data, cookie, status = 200, expected } = {}) {
  const res = await fetch(new URL(path, origin), {
    method,
    headers: {
      "Content-Type": "application/json",
      Origin: origin.origin,
      ...(cookie && { Cookie: cookie }),
    },
    body: data === undefined ? undefined : JSON.stringify(data),
    signal: AbortSignal.timeout(10000),
  });
  const result = await res.json();
  assert.equal(res.status, status, `${method} ${path}: ${JSON.stringify(result)}`);
  if (expected !== undefined) assert.deepEqual(result, expected);
  return {
    result,
    cookie: res.headers.getSetCookie().map((line) => line.split(";")[0]).join("; "),
  };
}

const { cookie: admin, result: account } = await request("/api/auth/sign-in/email", {
  method: "POST",
  data: { email: process.env.ADMIN_EMAIL, password: process.env.ADMIN_PASSWORD },
});
assert.equal(
  sql(`SELECT "userId" FROM session WHERE token=${quote(account.token)}`),
  account.user.id,
  "The Go origin must use the rehearsal database",
);

async function event(suffix) {
  const slug = `upload-regression-${Date.now()}-${suffix}`;
  const { result } = await request("/api/events", {
    method: "POST", data: { name: "Synthetic upload regression", slug, password }, cookie: admin, status: 201,
  });
  events.push(result.id);
  return { ...result, admin: `/api/upload/events/${result.id}/photos`, guest: `/api/gallery/${slug}/upload` };
}

async function unlock(event) {
  return (await request(`/api/gallery/${event.slug}/unlock`, { method: "POST", data: { password } })).cookie;
}

async function initialize(prefix, cookie, metadata, status = 200) {
  const { result } = await request(prefix + "/init", { method: "POST", data: { files: [metadata] }, cookie, status });
  return status === 200 ? result.photos[0] : result;
}

async function complete(prefix, cookie, ids, status = 202, expected = { ok: true }) {
  return request(prefix + "/complete", { method: "POST", data: { photoIds: ids }, cookie, status, expected });
}

async function put(upload, data, status = 200) {
  const res = await fetch(upload.uploadUrl, { method: "PUT", headers: { "Content-Type": "image/png" }, body: data });
  if (status === 200) assert.equal(res.status, 200);
  else assert.equal(res.ok, false, "signed PUT accepted a wrong size");
  await res.arrayBuffer();
}

async function published(event, id) {
  for (let attempt = 0; attempt < 30; attempt++) {
    const { result } = await request(event.admin + "/status", { cookie: admin });
    assert.equal(result.failed, 0);
    if (result.pending === 0) break;
    assert(attempt < 29, "worker did not publish the upload");
    await sleep(500);
  }
  const { result } = await request(`/api/events/${event.id}/photos/${id}/download`, { cookie: admin });
  const response = await fetch(result.url);
  assert(response.ok);
  assert.equal(sha(Buffer.from(await response.arrayBuffer())), sha(bytes));
}

const missing = { error: "Photo not found" };
const sizeError = { error: "Original was not uploaded with the expected size" };
const scopeError = { error: "Original has invalid object scope" };
const foreignOwner = `upload-regression-owner-${Date.now()}`;

try {
  const resumed = await event("resume");
  const wrongEvent = await event("foreign");
  const guest = await unlock(resumed);
  const secondGuest = await unlock(resumed);
  assert.notEqual(guest, secondGuest);
  const otherGuest = await unlock(wrongEvent);
  const adminInit = await initialize(resumed.admin, admin, file(bytes));
  await complete(resumed.guest, guest, [adminInit.id], 404, missing);
  const guestInit = await initialize(resumed.guest, guest, file(bytes));
  assert.equal(guestInit.id, adminInit.id);
  assert.notEqual(objectPath(adminInit), objectPath(guestInit));
  assert.equal(objectPath(await initialize(resumed.guest, guest, file(bytes))), objectPath(guestInit));
  await complete(resumed.guest, secondGuest, [adminInit.id], 404, missing);
  const secondInit = await initialize(resumed.guest, secondGuest, file(bytes));
  assert.equal(secondInit.id, adminInit.id);
  assert.notEqual(objectPath(guestInit), objectPath(secondInit));
  await complete(wrongEvent.guest, otherGuest, [adminInit.id], 404, missing);

  await put(guestInit, Buffer.concat([bytes, Buffer.of(0)]), 400);
  await put(guestInit, otherBytes);
  await complete(resumed.guest, guest, [guestInit.id], 409, { error: "Original was not uploaded with the expected SHA-256" });
  await s3.send(new PutObjectCommand({
    Bucket: bucket, Key: objectPath(guestInit), Body: bytes.subarray(1), ContentType: "image/png",
  }));
  await complete(resumed.guest, guest, [guestInit.id], 409, sizeError);
  assert.equal(sql(`SELECT (native_ready_at IS NULL)::text FROM photo WHERE id=${quote(guestInit.id)}`), "true");

  await put(guestInit, bytes);
  await complete(resumed.guest, secondGuest, [guestInit.id], 409, sizeError);
  await complete(resumed.guest, guest, [guestInit.id, "unknown-photo"], 404, missing);
  assert.equal(sql(`SELECT (native_ready_at IS NULL)::text FROM photo WHERE id=${quote(guestInit.id)}`), "true");
  await complete(resumed.guest, guest, [guestInit.id]);
  await complete(resumed.guest, guest, [guestInit.id]);
  await published(resumed, guestInit.id);
  assert.equal(sql(`SELECT count(*) FROM pixshar_object_cleanup
    WHERE key=${quote(resumed.id)} || '/' || ${quote(guestInit.id)} || '/incoming.png' AND NOT prefix`), "1");
  const duplicate = await initialize(resumed.admin, admin, file(bytes));
  assert.equal(duplicate.duplicate, true);
  assert.equal(duplicate.id, null);
  assert.equal(sql(`SELECT count(*) || ':' || min("uploadedBy") FROM photo WHERE "eventId"=${quote(resumed.id)}`), "1:ADMIN");
  console.log("Guest resume, credential/event isolation, wrong size/hash and stable deduplication passed.");

  const interrupted = await event("interrupted");
  const interruptedGuest = await unlock(interrupted);
  const interruptedUpload = await initialize(interrupted.guest, interruptedGuest, file(bytes));
  await put(interruptedUpload, bytes);
  sql(`UPDATE pixshar_guest_upload SET probe_at=now() WHERE photo_id=${quote(interruptedUpload.id)}`);
  await published(interrupted, interruptedUpload.id);
  await complete(interrupted.guest, interruptedGuest, [interruptedUpload.id]);
  console.log("Guest PUT recovered by the worker without Complete; later acknowledgement was idempotent.");

  const legacy = await event("legacy");
  const restored = await initialize(legacy.admin, admin, file(bytes));
  sql(`UPDATE photo SET status='FAILED',attempts=3,"lastError"='historical failure',native_upload_key=NULL,
    native_expected_size=NULL,"updatedAt"=now()-interval '2 days' WHERE id=${quote(restored.id)}`);
  const retry = await initialize(legacy.admin, admin, file(bytes));
  assert.equal(retry.id, restored.id);
  assert.equal(objectPath(retry), `${legacy.id}/${restored.id}/incoming.png`);
  assert.equal(objectPath(await initialize(legacy.admin, admin, file(bytes))), objectPath(retry));
  assert.equal(sql(`SELECT status || ':' || attempts || ':' || native_expected_size FROM photo WHERE id=${quote(restored.id)}`), `PENDING:0:${bytes.length}`);
  await put(retry, bytes);
  await complete(legacy.admin, admin, [retry.id]);
  await published(legacy, retry.id);

  const conflict = await event("conflict");
  const bad = await initialize(conflict.admin, admin, file(bytes));
  const neighbour = await initialize(conflict.admin, admin, file(otherBytes));
  sql(`UPDATE photo SET status='FAILED',attempts=3,"lastError"='historical failure'
    WHERE id=${quote(bad.id)}`);
  const snapshot = () => sql(`SELECT row_to_json(photo) FROM photo WHERE id=${quote(bad.id)}`);
  let before = snapshot();
  const conflictBody = { error: "Existing upload has different metadata" };
  assert.deepEqual(await initialize(conflict.admin, admin, { ...file(bytes), size: bytes.length + 1 }, 409), conflictBody);
  assert.equal(snapshot(), before);
  await request(conflict.admin + "/init", {
    method: "POST", cookie: admin, status: 409, expected: conflictBody,
    data: { files: [{ ...file(bytes), fileHash: "0".repeat(64) }, { ...file(bytes), size: bytes.length + 1 }] },
  });
  assert.equal(sql(`SELECT count(*) FROM photo WHERE "eventId"=${quote(conflict.id)}`), "2");
  assert.equal(snapshot(), before);
  sql(`UPDATE photo SET "originalKey"=${quote(neighbour.id)} || '/original.png' WHERE id=${quote(bad.id)}`);
  before = snapshot();
  assert.deepEqual(await initialize(conflict.admin, admin, file(bytes), 409), conflictBody);
  assert.equal(snapshot(), before);
  const wrongKey = `${conflict.id}/${neighbour.id}/original.png`;
  sql(`UPDATE photo SET status='PENDING',native_upload_key=NULL,native_expected_size=NULL,
    native_probe_at=now()+interval '10 minutes',"originalKey"=${quote(conflict.id)} || '/' || ${quote(neighbour.id)} || '/original.png'
    WHERE id=${quote(bad.id)}`);
  await s3.send(new PutObjectCommand({ Bucket: bucket, Key: wrongKey, Body: bytes, ContentType: "image/png" }));
  await complete(conflict.admin, admin, [bad.id], 409, scopeError);
  await request(`/api/events/${conflict.id}/photos/${bad.id}/download`, { cookie: admin, status: 404, expected: missing });
  assert.equal(sql(`SELECT (native_ready_at IS NULL)::text FROM photo WHERE id=${quote(bad.id)}`), "true");
  console.log("Legacy failed-row adoption, conflict rollback and imported sibling-key rejection passed.");

  await request(wrongEvent.admin + "/status", { cookie: admin, expected: { total: 0, pending: 0, processed: 0, failed: 0 } });
  await request("/api/upload/events/unknown-synthetic-event/photos/status", { cookie: admin, status: 403, expected: { error: "Forbidden" } });
  await request("/api/events/unknown-synthetic-event", { cookie: admin, status: 404, expected: { error: "Event not found" } });
  sql(`INSERT INTO "user"(id,email,"emailVerified","createdAt","updatedAt")
    VALUES (${quote(foreignOwner)},${quote(foreignOwner)} || '@example.invalid',false,now(),now());
    UPDATE event SET "createdById"=${quote(foreignOwner)} WHERE id=${quote(wrongEvent.id)}`);
  await request(wrongEvent.admin + "/status", { cookie: admin, status: 403, expected: { error: "Forbidden" } });
  sql(`UPDATE event SET "createdById"=${quote(account.user.id)} WHERE id=${quote(wrongEvent.id)}`);
  console.log("Owned, missing and foreign admin upload status contracts passed.");
} finally {
  for (const id of events) {
    // Restore ownership if an assertion interrupted the owner-boundary check.
    sql(`UPDATE event SET "createdById"=${quote(account.user.id)} WHERE id=${quote(id)}`);
    await request(`/api/events/${id}`, { method: "DELETE", cookie: admin });
  }
  sql(`DELETE FROM "user" WHERE id=${quote(foreignOwner)}`);
}
