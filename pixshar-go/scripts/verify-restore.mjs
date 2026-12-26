import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { once } from "node:events";
import { setTimeout as sleep } from "node:timers/promises";
import { fileURLToPath } from "node:url";
import {
  S3Client,
  CreateBucketCommand,
  GetObjectCommand,
  PutObjectCommand,
  paginateListObjectsV2,
} from "@aws-sdk/client-s3";

const [sourceContainer, targetContainer, targetS3, binary, targetPort = "18114"] =
  process.argv.slice(2);
const source = new URL(process.env.PIXSHAR_TEST_API ?? "");
const sourceDb = new URL(process.env.DATABASE_URL ?? "");
assert(["localhost", "127.0.0.1"].includes(source.hostname));
assert.match(sourceContainer, /^pixshar-go-rust-check-postgres-1$/);
assert.match(targetContainer, /^pixshar-go-fixture-postgres-1$/);
assert.equal(new URL(targetS3).hostname, "127.0.0.1");
const docker = (args, options = {}) =>
  execFileSync("docker", args, { maxBuffer: 8 << 20, ...options });
assert.equal(
  docker(["port", sourceContainer, "5432/tcp"]).toString().trim(),
  `127.0.0.1:${sourceDb.port}`,
);
const targetPg = docker(["port", targetContainer, "5432/tcp"]).toString().trim().split(":").at(-1);
const nonce = Date.now();
const database = `pixshar_go_restore_${nonce}`;
const bucket = `pixshar-go-restore-${nonce}`;
const destination = `http://127.0.0.1:${targetPort}`;
const path = "/api/gallery/pixshar-comparison";
const user = process.env.ADMIN_EMAIL;
const password = process.env.ADMIN_PASSWORD;

async function request(base, route, { data, cookie } = {}) {
  const response = await fetch(new URL(route, base), {
    method: data ? "POST" : "GET",
    headers: {
      ...(cookie && { Cookie: cookie }),
      ...(data && { "Content-Type": "application/json", Origin: new URL(base).origin }),
    },
    body: data && JSON.stringify(data),
  });
  const result = await response.text();
  assert(response.ok, `${route}: ${response.status} ${result}`);
  return {
    result: JSON.parse(result),
    cookie: response.headers
      .getSetCookie()
      .map((line) => line.split(";")[0])
      .join("; "),
  };
}
const { cookie: admin, result: signed } = await request(source, "/api/auth/sign-in/email", {
  data: { email: user, password },
});
const { cookie: short } = await request(source, "/api/auth/sign-in/email", {
  data: { email: user, password, rememberMe: false },
});
const { cookie: guest } = await request(source, path + "/unlock", {
  data: { password: "gallery-fixture" },
});
const { result: gallery } = await request(source, path, { cookie: guest });
const { result: archived } = await request(source, path + "/download", { cookie: guest });
assert(archived.variants.DISPLAY.parts.length > 0 && archived.variants.ORIGINAL.parts.length > 0);
const { result: events } = await request(source, "/api/events", { cookie: admin });
const event = events.find(({ slug }) => slug === "pixshar-comparison");
assert.equal(event.id, gallery.id);

const credentials = {
  accessKeyId: process.env.S3_ACCESS_KEY,
  secretAccessKey: process.env.S3_SECRET_KEY,
};
function client(endpoint) {
  return new S3Client({
    endpoint,
    forcePathStyle: true,
    region: process.env.S3_REGION,
    credentials,
  });
}
const fromS3 = client(process.env.S3_ENDPOINT);
const toS3 = client(targetS3);
const dump = docker(["exec", sourceContainer, "pg_dump", "-U", "pixshar", "-Fc", "pixshar"]);
docker(["exec", targetContainer, "createdb", "-U", "pixshar", database]);
docker(
  ["exec", "-i", targetContainer, "pg_restore", "-U", "pixshar", "-d", database, "--exit-on-error"],
  { input: dump },
);
await toS3.send(new CreateBucketCommand({ Bucket: bucket }));
let objects = 0;
for await (const page of paginateListObjectsV2(
  { client: fromS3 },
  {
    Bucket: process.env.S3_BUCKET,
    Prefix: event.id + "/",
  },
)) {
  for (const { Key } of page.Contents ?? []) {
    const object = await fromS3.send(new GetObjectCommand({ Bucket: process.env.S3_BUCKET, Key }));
    const bytes = await object.Body.transformToByteArray();
    await toS3.send(
      new PutObjectCommand({ Bucket: bucket, Key, Body: bytes, ContentType: object.ContentType }),
    );
    objects++;
  }
}

const cwd = fileURLToPath(new URL("../", import.meta.url));
const env = {
  ...process.env,
  DATABASE_URL: `postgres://pixshar:pixshar@127.0.0.1:${targetPg}/${database}`,
  DB_CONNECTION: "",
  APP_URL: destination,
  SERVER_HOST: "127.0.0.1",
  SERVER_PORT: targetPort,
  PIXSHAR_METRICS_PORT: "0",
  SESSION_DRIVER: "memory",
  CACHE_STORE: "memory",
  S3_ENDPOINT: targetS3,
  S3_PUBLIC_ENDPOINT: targetS3,
  S3_BUCKET: bucket,
};
execFileSync(binary, ["pixshar:migrate"], { cwd, env });
const server = spawn(binary, ["serve"], { cwd, env, stdio: "ignore" });
const stopped = once(server, "exit");
async function contents(url) {
  const response = await fetch(url);
  assert(response.ok, `download status ${response.status}`);
  return Buffer.from(await response.arrayBuffer());
}
const digest = (bytes) => createHash("sha256").update(bytes).digest("hex");
try {
  for (let attempt = 0; attempt < 30; attempt++) {
    if (
      await fetch(destination + "/health").then(
        (response) => response.ok,
        () => false,
      )
    )
      break;
    assert(attempt < 29, "restore app did not start");
    await sleep(100);
  }
  const { result: session } = await request(
    destination,
    "/api/auth/get-session?disableRefresh=true",
    { cookie: admin },
  );
  assert.equal(session.session.token, signed.token);
  const { result: temp } = await request(destination, "/api/auth/get-session", { cookie: short });
  assert.equal(Date.parse(temp.session.expiresAt) - Date.parse(temp.session.createdAt), 86400000);
  assert.match(signed.token, /^[a-zA-Z0-9]+$/);
  docker([
    "exec",
    targetContainer,
    "psql",
    "-v",
    "ON_ERROR_STOP=1",
    "-U",
    "pixshar",
    "-d",
    database,
    "-c",
    `UPDATE session SET "expiresAt"=now()+interval '5 minutes',
     "createdAt"=now()+interval '5 minutes'-interval '7 days' WHERE token='${signed.token}'`,
  ]);
  await request(destination, "/api/events", { cookie: admin });
  const { result: renewed } = await request(
    destination,
    "/api/auth/get-session?disableRefresh=true",
    { cookie: admin },
  );
  assert.equal(renewed.session.token, signed.token);
  assert(Date.parse(renewed.session.expiresAt) - Date.now() > 6 * 86400000);
  const { result: detail } = await request(destination, "/api/events/" + gallery.id, {
    cookie: admin,
  });
  assert.equal(detail.password, "gallery-fixture");
  const { result: restored } = await request(destination, path, { cookie: guest });
  assert.equal(restored.id, gallery.id);
  assert.deepEqual(
    restored.photos.map(({ id }) => id).sort(),
    gallery.photos.map(({ id }) => id).sort(),
  );
  for (const photo of gallery.photos) {
    const other = restored.photos.find(({ id }) => id === photo.id);
    for (const field of ["thumbUrl", "displayUrl"]) {
      assert.equal(digest(await contents(photo[field])), digest(await contents(other[field])));
    }
    const route = path + "/photos/" + photo.id + "/download";
    const original = (await request(source, route, { cookie: guest })).result;
    const copy = (await request(destination, route, { cookie: guest })).result;
    assert.equal(digest(await contents(original.url)), digest(await contents(copy.url)));
  }
  const { result: restoreArchives } = await request(destination, path + "/download", {
    cookie: guest,
  });
  for (const quality of ["DISPLAY", "ORIGINAL"]) {
    const before = archived.variants[quality].parts;
    const after = restoreArchives.variants[quality].parts;
    assert.deepEqual(
      after.map(({ index, membershipSig }) => [index, membershipSig]),
      before.map(({ index, membershipSig }) => [index, membershipSig]),
    );
    for (let i = 0; i < before.length; i++) {
      const bytes = await contents(after[i].url);
      assert.equal(digest(bytes), digest(await contents(before[i].url)));
      execFileSync(
        "python3",
        [
          "-c",
          "import io,sys,zipfile; assert zipfile.ZipFile(io.BytesIO(sys.stdin.buffer.read())).testzip() is None",
        ],
        { input: bytes },
      );
    }
  }
  console.log(
    `Restored ${restored.photos.length} photos and ${objects} objects with unchanged media and ZIP bytes, part indices and membership. Restored short and persistent admin sessions and guest session. Database ${database}, bucket ${bucket}.`,
  );
} finally {
  server.kill("SIGTERM");
  await stopped;
}
