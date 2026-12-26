import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { once } from "node:events";
import { createServer, request as httpRequest } from "node:http";
import { resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { createHash } from "node:crypto";
import { readFile } from "node:fs/promises";
import { setTimeout as sleep } from "node:timers/promises";
import { HeadObjectCommand, PutObjectCommand, S3Client } from "@aws-sdk/client-s3";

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
assert.equal(
  docker("port", container.replace("-postgres-", "-minio-"), "9000/tcp"),
  `127.0.0.1:${endpoint.port}`,
);
const sql = (statement) =>
  docker(
    "exec",
    container,
    "psql",
    "-v",
    "ON_ERROR_STOP=1",
    "-U",
    "pixshar",
    "-d",
    "pixshar",
    "-Atc",
    statement,
  );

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
const objectPath = (upload) =>
  decodeURIComponent(new URL(upload.uploadUrl).pathname).slice(bucket.length + 2);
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
    ...(data === undefined ? {} : { body: JSON.stringify(data) }),
    signal: AbortSignal.timeout(10000),
  });
  const result = await res.json();
  assert.equal(res.status, status, `${method} ${path}: ${JSON.stringify(result)}`);
  if (expected !== undefined) assert.deepEqual(result, expected);
  return {
    result,
    cookie: res.headers
      .getSetCookie()
      .map((line) => line.split(";")[0])
      .join("; "),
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
    method: "POST",
    data: { name: "Synthetic upload regression", slug, password },
    cookie: admin,
    status: 201,
  });
  events.push(result.id);
  return {
    ...result,
    admin: `/api/upload/events/${result.id}/photos`,
    guest: `/api/gallery/${slug}/upload`,
  };
}

async function unlock(event) {
  return (
    await request(`/api/gallery/${event.slug}/unlock`, { method: "POST", data: { password } })
  ).cookie;
}

async function initialize(prefix, cookie, metadata, status = 200) {
  const { result } = await request(prefix + "/init", {
    method: "POST",
    data: { files: [metadata] },
    cookie,
    status,
  });
  return status === 200 ? result.photos[0] : result;
}

async function complete(prefix, cookie, ids, status = 202, expected = { ok: true }) {
  return request(prefix + "/complete", {
    method: "POST",
    data: { photoIds: ids },
    cookie,
    status,
    expected,
  });
}

async function put(upload, data, status = 200) {
  const res = await fetch(upload.uploadUrl, {
    method: "PUT",
    headers: { "Content-Type": "image/png" },
    body: data,
  });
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
  const { result } = await request(`/api/events/${event.id}/photos/${id}/download`, {
    cookie: admin,
  });
  const response = await fetch(result.url);
  assert(response.ok);
  assert.equal(sha(Buffer.from(await response.arrayBuffer())), sha(bytes));
}

const missing = { error: "Photo not found" };
const sizeError = { error: "Original was not uploaded with the expected size" };
const scopeError = { error: "Original has invalid object scope" };
const foreignOwner = `upload-regression-owner-${Date.now()}`;

const workerBinary = process.argv[3] && resolve(process.argv[3]);
const workers = new Map();
const blockedGets = new Set();
const delayedGets = new Map();
const failedGets = new Map();
const seenGets = new Set();
let proxy;

async function startWorkers(count) {
  if (!proxy) {
    proxy = createServer((incoming, response) => {
      const key = decodeURIComponent(new URL(incoming.url, endpoint).pathname).slice(
        bucket.length + 2,
      );
      if (incoming.method === "GET") {
        seenGets.add(key);
        if (blockedGets.has(key)) {
          failedGets.set(key, (failedGets.get(key) ?? 0) + 1);
          response.writeHead(503, { "Content-Type": "application/xml" });
          response.end(
            "<Error><Code>ServiceUnavailable</Code><Message>Synthetic recovery fixture outage</Message></Error>",
          );
          return;
        }
      }
      const delay = incoming.method === "GET" && delayedGets.get(key);
      if (delay) delayedGets.delete(key);
      const upstream = httpRequest(
        new URL(incoming.url, endpoint),
        {
          method: incoming.method,
          headers: incoming.headers,
        },
        async (result) => {
          if (delay) {
            // Buffer the real MinIO response before replacing the stage.
            const chunks = [];
            for await (const chunk of result) chunks.push(chunk);
            delay.observed.resolve({ status: result.statusCode, body: Buffer.concat(chunks) });
            await delay.release.promise;
            response.writeHead(result.statusCode, result.headers);
            response.end(Buffer.concat(chunks));
            return;
          }
          response.writeHead(result.statusCode, result.headers);
          result.pipe(response);
        },
      );
      upstream.on("error", () => response.destroy());
      response.on("close", () => upstream.destroy());
      incoming.pipe(upstream);
    });
    proxy.listen(0, "127.0.0.1");
    await once(proxy, "listening");
  }
  for (let i = 0; i < count; i++) {
    const child = spawn(workerBinary, ["pixshar:work"], {
      cwd: fileURLToPath(new URL("../", import.meta.url)),
      env: {
        ...process.env,
        S3_ENDPOINT: `http://127.0.0.1:${proxy.address().port}`,
        PIXSHAR_METRICS_PORT: "0",
      },
      stdio: "inherit",
    });
    workers.set(child, once(child, "exit"));
  }
}

async function stopWorkers(signal = "SIGTERM") {
  for (const [child, done] of workers) {
    child.kill(signal);
    await done;
    workers.delete(child);
  }
}

async function eventually(note, test) {
  for (let attempt = 0; attempt < 75; attempt++) {
    if (await test()) return;
    await sleep(400);
  }
  assert.fail(note);
}

async function stagingExists(key) {
  try {
    await s3.send(new HeadObjectCommand({ Bucket: bucket, Key: key }));
    return true;
  } catch (error) {
    if (error.$metadata?.httpStatusCode === 404) return false;
    throw error;
  }
}

const sqlKey = (key) => {
  assert.match(key, /^[a-z0-9_./-]+$/);
  return `'${key}'`;
};

function expireReservation(upload) {
  const id = quote(upload.id);
  sql(`UPDATE pixshar_guest_upload SET expires_at=now()-interval '2 minutes',put_expires_at=now()-interval '2 minutes',probe_at=now()-interval '1 minute'
        WHERE photo_id=${id};
       UPDATE photo SET "updatedAt"=now()-interval '17 minutes',native_probe_at=now()-interval '1 minute'
        WHERE id=${id};
       UPDATE pixshar_object_cleanup SET scheduled_at=now()-interval '1 minute'
        WHERE NOT prefix AND key LIKE '%/' || ${id} || '/%'`);
}

async function rehearseDelayedProbe(useGuest) {
  const album = await event(useGuest ? "late-404" : "late-hash");
  const actor = useGuest ? await unlock(album) : admin;
  const route = useGuest ? album.guest : album.admin;
  const upload = await initialize(route, actor, file(bytes));
  const id = quote(upload.id);
  const key = objectPath(upload);
  const signedAt = new URL(upload.uploadUrl).searchParams.get("X-Amz-Date");
  assert.match(signedAt, /^\d{8}T\d{6}Z$/);
  const expires =
    Date.UTC(
      +signedAt.slice(0, 4),
      +signedAt.slice(4, 6) - 1,
      +signedAt.slice(6, 8),
      +signedAt.slice(9, 11),
      +signedAt.slice(11, 13),
      +signedAt.slice(13, 15),
    ) /
      1000 +
    900;
  const grant = `FROM pixshar_guest_upload WHERE photo_id=${id}`;
  const photo = `FROM photo WHERE id=${id}`;
  const expiryColumn = useGuest ? "put_expires_at" : "native_put_expires_at";
  const reservation = useGuest ? grant : photo;
  assert.equal(
    sql(`SELECT (extract(epoch from ${expiryColumn})>=${expires})::text ${reservation}`),
    "true",
  );

  // The canonical case replaces real but incorrect bytes rather than filling an empty key.
  if (!useGuest) await put(upload, otherBytes);
  const barrier = { observed: Promise.withResolvers(), release: Promise.withResolvers() };
  delayedGets.set(key, barrier);
  const inFlight = httpRequest(upload.uploadUrl, {
    method: "PUT",
    headers: { "Content-Type": "image/png", "Content-Length": bytes.length },
    signal: AbortSignal.timeout(15000),
  });
  const response = once(inFlight, "response");
  response.catch(() => {});
  inFlight.flushHeaders();
  try {
    if (useGuest) {
      // Model separate clocks: HTTP permission has already ended but the latest issued PUT still has recovery grace.
      sql(`UPDATE pixshar_guest_upload SET expires_at=now()-interval '2 minutes',
           put_expires_at=now()-interval '54 seconds',probe_at=now() WHERE photo_id=${id};
           UPDATE photo SET "updatedAt"=now()-interval '17 minutes',native_probe_at=now() WHERE id=${id};
           UPDATE pixshar_object_cleanup SET scheduled_at=now()-interval '1 minute'
           WHERE key=${sqlKey(key)} AND NOT prefix`);
    } else {
      sql(`UPDATE photo SET "updatedAt"=now()-interval '15 minutes 54 seconds',
           native_put_expires_at=now()-interval '54 seconds',native_probe_at=now() WHERE id=${id}`);
    }
    const observed = await Promise.race([barrier.observed.promise, sleep(10000).then(() => null)]);
    assert.equal(observed.status, useGuest ? 404 : 200);
    if (!useGuest) assert.equal(sha(observed.body), sha(otherBytes));
    inFlight.end(bytes);
    const [putResult] = await response;
    putResult.resume();
    assert.equal(putResult.statusCode, 200);
    assert(await stagingExists(key));
    const closed = () =>
      sql(`SELECT (${expiryColumn}+interval '1 minute'<=now())::text ${reservation}`);
    assert.equal(closed(), "false", "the legitimate body landed before the recovery window closed");
    if (useGuest) await complete(route, actor, [upload.id], 404, missing);
    await eventually("PUT grace period did not end", () => closed() === "true");
    barrier.release.resolve();

    const probeColumn = useGuest ? "probe_at" : "native_probe_at";
    await eventually("worker did not reschedule the stale negative observation", () => {
      const retry = sql(`SELECT (${probeColumn} BETWEEN now() AND now()+interval '30 seconds')::text
                        ${reservation}${useGuest ? "" : " AND status='PENDING'"}`);
      assert(
        retry,
        "the delayed negative result invalidated a reservation for bytes that had already landed",
      );
      return retry === "true";
    });
    assert(await stagingExists(key));
    if (useGuest) {
      assert.equal(
        sql(
          `SELECT count(*) FROM pixshar_object_cleanup WHERE key=${sqlKey(key)} AND scheduled_at<=now()`,
        ),
        "1",
      );
      sql(`UPDATE pixshar_guest_upload SET probe_at=now() WHERE photo_id=${id}`);
    } else {
      sql(`UPDATE photo SET native_probe_at=now() WHERE id=${id}`);
    }
    await published(album, upload.id);
    if (useGuest) await complete(route, actor, [upload.id], 404, missing);
    assert.equal(sql(`SELECT attempts FROM photo WHERE id=${id}`), "1");
    assert.equal(sql(`SELECT "processedPhotoCount" FROM event WHERE id=${quote(album.id)}`), "1");
    console.log(
      `Delayed MinIO ${useGuest ? "404" : "hash mismatch"} crossed the PUT grace deadline; the already-landed upload published once with identical bytes.`,
    );
  } finally {
    barrier.release.resolve();
    delayedGets.delete(key);
    inFlight.destroy();
    await response.catch(() => {});
  }
}

async function rehearseExpiredGuestUploads() {
  await stopWorkers("SIGKILL");
  const pending = async (label) => {
    const album = await event(label);
    const cookie = await unlock(album);
    const upload = await initialize(album.guest, cookie, file(bytes));
    return { album, cookie, upload, key: objectPath(upload) };
  };
  const recovered = await pending("expired");
  const retryGuest = await unlock(recovered.album);
  const retryUpload = await initialize(recovered.album.guest, retryGuest, file(bytes));
  assert.equal(retryUpload.id, recovered.upload.id);
  await put(recovered.upload, bytes);
  await put(retryUpload, bytes);
  assert(await stagingExists(recovered.key));
  expireReservation(recovered.upload);
  await complete(recovered.album.guest, recovered.cookie, [recovered.upload.id], 404, missing);

  const missingObject = await pending("expired-missing");
  expireReservation(missingObject.upload);
  const oversized = await pending("expired-oversized");
  await s3.send(
    new PutObjectCommand({
      Bucket: bucket,
      Key: oversized.key,
      Body: Buffer.alloc((50 << 20) + 1),
      ContentType: "image/png",
    }),
  );
  expireReservation(oversized.upload);

  const wrongHash = await pending("expired-hash");
  await put(wrongHash.upload, otherBytes);
  expireReservation(wrongHash.upload);
  const wrongType = await pending("expired-type");
  await s3.send(
    new PutObjectCommand({
      Bucket: bucket,
      Key: wrongType.key,
      Body: bytes,
      ContentType: "image/jpeg",
    }),
  );
  expireReservation(wrongType.upload);

  const revoked = await pending("revoked");
  await put(revoked.upload, bytes);
  expireReservation(revoked.upload);
  sql(`DELETE FROM pixshar_guest_upload WHERE photo_id=${quote(revoked.upload.id)}`);
  const incorrect = await pending("incorrect-key");
  const wrongPath = incorrect.key.replace(incorrect.upload.id, "sibling-photo");
  await s3.send(
    new PutObjectCommand({ Bucket: bucket, Key: wrongPath, Body: bytes, ContentType: "image/png" }),
  );
  sql(
    `UPDATE pixshar_guest_upload SET object_key=${sqlKey(wrongPath)} WHERE photo_id=${quote(incorrect.upload.id)}`,
  );
  expireReservation(incorrect.upload);

  const removedPhoto = await pending("removed-photo");
  const removedEvent = await pending("removed-event");
  for (const removed of [removedPhoto, removedEvent]) {
    const resize = removed === removedPhoto ? `/photos/${removed.upload.id}` : "";
    await request(`/api/events/${removed.album.id}` + resize, { method: "DELETE", cookie: admin });
    if (removed === removedEvent) events.splice(events.indexOf(removed.album.id), 1);
    assert.equal(
      sql(`SELECT count(*) FROM pixshar_guest_upload WHERE photo_id=${quote(removed.upload.id)}`),
      "0",
    );
    // A presigned PUT issued before deletion can still write stage bytes.
    await put(removed.upload, bytes);
    sql(`UPDATE pixshar_object_cleanup SET scheduled_at=now()-interval '1 minute'
         WHERE prefix AND key LIKE ${sqlKey(removed.album.id + "/")} || '%'`);
  }

  const temporary = await pending("temporary-store-error");
  await put(temporary.upload, bytes);
  expireReservation(temporary.upload);
  blockedGets.add(temporary.key);
  await startWorkers(2);

  await published(recovered.album, recovered.upload.id);
  await complete(recovered.album.guest, recovered.cookie, [recovered.upload.id], 404, missing);
  const duplicate = await initialize(recovered.album.guest, recovered.cookie, file(bytes));
  assert.equal(duplicate.duplicate, true);
  assert.equal(duplicate.id, null);
  const recoveredID = quote(recovered.upload.id);
  assert.equal(
    sql(`SELECT attempts || ':' || "uploadedBy" FROM photo WHERE id=${recoveredID}`),
    "1:GUEST",
  );
  assert.equal(
    sql(`SELECT "processedPhotoCount" FROM event WHERE id=${quote(recovered.album.id)}`),
    "1",
  );

  await eventually(
    "guest recovery did not retry after the injected 503",
    () =>
      (failedGets.get(temporary.key) ?? 0) > 0 &&
      sql(`SELECT count(*) FROM pixshar_guest_upload WHERE photo_id=${quote(temporary.upload.id)}
         AND probe_at BETWEEN now() AND now()+interval '30 seconds'`) === "1",
  );
  assert(await stagingExists(temporary.key));
  assert.equal(sql(`SELECT status FROM photo WHERE id=${quote(temporary.upload.id)}`), "PENDING");
  blockedGets.delete(temporary.key);
  sql(
    `UPDATE pixshar_guest_upload SET probe_at=now() WHERE photo_id=${quote(temporary.upload.id)}`,
  );
  await published(temporary.album, temporary.upload.id);

  for (const rejected of [missingObject, oversized, wrongHash, wrongType, revoked, incorrect]) {
    const id = quote(rejected.upload.id);
    await eventually(
      "recovery did not settle a rejected expired grant",
      () => sql(`SELECT count(*) FROM pixshar_guest_upload WHERE photo_id=${id}`) === "0",
    );
    sql(`UPDATE photo SET native_probe_at=now() WHERE id=${id}`);
    await eventually(
      "photo did not fail after the last invalid or missing candidate was retired",
      () => sql(`SELECT status FROM photo WHERE id=${id}`) === "FAILED",
    );
    await eventually(
      "expired orphan staging object was not removed",
      async () => !(await stagingExists(rejected.key)),
    );
    const original = `${rejected.album.id}/${rejected.upload.id}/original.png`;
    assert.equal(await stagingExists(original), false);
  }
  assert.equal(seenGets.has(wrongPath), false, "worker read an object outside the reserved path");
  for (const removed of [removedPhoto, removedEvent]) {
    const id = quote(removed.upload.id);
    await eventually(
      "removed photo's late staged PUT was not cleaned",
      async () => !(await stagingExists(removed.key)),
    );
    assert.equal(sql(`SELECT count(*) FROM photo WHERE id=${id}`), "0");
    assert.equal(
      await stagingExists(`${removed.album.id}/${removed.upload.id}/original.png`),
      false,
    );
  }
  console.log(
    "Expired guest PUT recovered with two workers; one publication, unchanged bytes, expired HTTP Complete denied.",
  );
  console.log(
    "MinIO 503 retried with stage intact; absent, oversized, wrong MIME/hash, invalid scope, revoked and deleted uploads did not publish.",
  );
}

try {
  if (workerBinary) await startWorkers(1);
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
  assert.equal(
    objectPath(await initialize(resumed.guest, guest, file(bytes))),
    objectPath(guestInit),
  );
  await complete(resumed.guest, secondGuest, [adminInit.id], 404, missing);
  const secondInit = await initialize(resumed.guest, secondGuest, file(bytes));
  assert.equal(secondInit.id, adminInit.id);
  assert.notEqual(objectPath(guestInit), objectPath(secondInit));
  await complete(wrongEvent.guest, otherGuest, [adminInit.id], 404, missing);

  await put(guestInit, Buffer.concat([bytes, Buffer.of(0)]), 400);
  await put(guestInit, otherBytes);
  await complete(resumed.guest, guest, [guestInit.id], 409, {
    error: "Original was not uploaded with the expected SHA-256",
  });
  await s3.send(
    new PutObjectCommand({
      Bucket: bucket,
      Key: objectPath(guestInit),
      Body: bytes.subarray(1),
      ContentType: "image/png",
    }),
  );
  await complete(resumed.guest, guest, [guestInit.id], 409, sizeError);
  assert.equal(
    sql(`SELECT (native_ready_at IS NULL)::text FROM photo WHERE id=${quote(guestInit.id)}`),
    "true",
  );

  await put(guestInit, bytes);
  await complete(resumed.guest, secondGuest, [guestInit.id], 409, sizeError);
  await complete(resumed.guest, guest, [guestInit.id, "unknown-photo"], 404, missing);
  assert.equal(
    sql(`SELECT (native_ready_at IS NULL)::text FROM photo WHERE id=${quote(guestInit.id)}`),
    "true",
  );
  await complete(resumed.guest, guest, [guestInit.id]);
  await complete(resumed.guest, guest, [guestInit.id]);
  await published(resumed, guestInit.id);
  assert.equal(
    sql(`SELECT count(*) FROM pixshar_object_cleanup
    WHERE key=${quote(resumed.id)} || '/' || ${quote(guestInit.id)} || '/incoming.png' AND NOT prefix`),
    "1",
  );
  const duplicate = await initialize(resumed.admin, admin, file(bytes));
  assert.equal(duplicate.duplicate, true);
  assert.equal(duplicate.id, null);
  assert.equal(
    sql(
      `SELECT count(*) || ':' || min("uploadedBy") FROM photo WHERE "eventId"=${quote(resumed.id)}`,
    ),
    "1:ADMIN",
  );
  console.log(
    "Guest resume, credential/event isolation, wrong size/hash and stable deduplication passed.",
  );

  const interrupted = await event("interrupted");
  const interruptedGuest = await unlock(interrupted);
  const interruptedUpload = await initialize(interrupted.guest, interruptedGuest, file(bytes));
  await put(interruptedUpload, bytes);
  sql(
    `UPDATE pixshar_guest_upload SET probe_at=now() WHERE photo_id=${quote(interruptedUpload.id)}`,
  );
  await published(interrupted, interruptedUpload.id);
  await complete(interrupted.guest, interruptedGuest, [interruptedUpload.id]);
  console.log(
    "Guest PUT recovered by the worker without Complete; later acknowledgement was idempotent.",
  );

  const legacy = await event("legacy");
  const restored = await initialize(legacy.admin, admin, file(bytes));
  sql(`UPDATE photo SET status='FAILED',attempts=3,"lastError"='historical failure',native_upload_key=NULL,
    native_expected_size=NULL,"updatedAt"=now()-interval '2 days' WHERE id=${quote(restored.id)}`);
  const retry = await initialize(legacy.admin, admin, file(bytes));
  assert.equal(retry.id, restored.id);
  assert.equal(objectPath(retry), `${legacy.id}/${restored.id}/incoming.png`);
  assert.equal(objectPath(await initialize(legacy.admin, admin, file(bytes))), objectPath(retry));
  assert.equal(
    sql(
      `SELECT status || ':' || attempts || ':' || native_expected_size FROM photo WHERE id=${quote(restored.id)}`,
    ),
    `PENDING:0:${bytes.length}`,
  );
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
  assert.deepEqual(
    await initialize(conflict.admin, admin, { ...file(bytes), size: bytes.length + 1 }, 409),
    conflictBody,
  );
  assert.equal(snapshot(), before);
  await request(conflict.admin + "/init", {
    method: "POST",
    cookie: admin,
    status: 409,
    expected: conflictBody,
    data: {
      files: [
        { ...file(bytes), fileHash: "0".repeat(64) },
        { ...file(bytes), size: bytes.length + 1 },
      ],
    },
  });
  assert.equal(sql(`SELECT count(*) FROM photo WHERE "eventId"=${quote(conflict.id)}`), "2");
  assert.equal(snapshot(), before);
  sql(
    `UPDATE photo SET "originalKey"=${quote(neighbour.id)} || '/original.png' WHERE id=${quote(bad.id)}`,
  );
  before = snapshot();
  assert.deepEqual(await initialize(conflict.admin, admin, file(bytes), 409), conflictBody);
  assert.equal(snapshot(), before);
  const wrongKey = `${conflict.id}/${neighbour.id}/original.png`;
  sql(`UPDATE photo SET status='PENDING',native_upload_key=NULL,native_expected_size=NULL,
    native_probe_at=now()+interval '10 minutes',"originalKey"=${quote(conflict.id)} || '/' || ${quote(neighbour.id)} || '/original.png'
    WHERE id=${quote(bad.id)}`);
  await s3.send(
    new PutObjectCommand({ Bucket: bucket, Key: wrongKey, Body: bytes, ContentType: "image/png" }),
  );
  await complete(conflict.admin, admin, [bad.id], 409, scopeError);
  await request(`/api/events/${conflict.id}/photos/${bad.id}/download`, {
    cookie: admin,
    status: 404,
    expected: missing,
  });
  assert.equal(
    sql(`SELECT (native_ready_at IS NULL)::text FROM photo WHERE id=${quote(bad.id)}`),
    "true",
  );
  console.log(
    "Legacy failed-row adoption, conflict rollback and imported sibling-key rejection passed.",
  );

  await request(wrongEvent.admin + "/status", {
    cookie: admin,
    expected: { total: 0, pending: 0, processed: 0, failed: 0 },
  });
  await request("/api/upload/events/unknown-synthetic-event/photos/status", {
    cookie: admin,
    status: 403,
    expected: { error: "Forbidden" },
  });
  await request("/api/events/unknown-synthetic-event", {
    cookie: admin,
    status: 404,
    expected: { error: "Event not found" },
  });
  sql(`INSERT INTO "user"(id,email,"emailVerified","createdAt","updatedAt")
    VALUES (${quote(foreignOwner)},${quote(foreignOwner)} || '@example.invalid',false,now(),now());
    UPDATE event SET "createdById"=${quote(foreignOwner)} WHERE id=${quote(wrongEvent.id)}`);
  await request(wrongEvent.admin + "/status", {
    cookie: admin,
    status: 403,
    expected: { error: "Forbidden" },
  });
  sql(`UPDATE event SET "createdById"=${quote(account.user.id)} WHERE id=${quote(wrongEvent.id)}`);
  console.log("Owned, missing and foreign admin upload status contracts passed.");
  if (workerBinary) {
    await rehearseDelayedProbe(true);
    await rehearseDelayedProbe(false);
    await rehearseExpiredGuestUploads();
  }
} finally {
  try {
    for (const id of events) {
      // Restore ownership if an assertion interrupted the owner-boundary check.
      sql(`UPDATE event SET "createdById"=${quote(account.user.id)} WHERE id=${quote(id)}`);
      await request(`/api/events/${id}`, { method: "DELETE", cookie: admin });
    }
    sql(`DELETE FROM "user" WHERE id=${quote(foreignOwner)}`);
  } finally {
    await stopWorkers();
    proxy?.close();
  }
}
