import { S3Client, PutObjectCommand } from '@aws-sdk/client-s3';
import assert from 'node:assert/strict';
import { execFileSync, spawn } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { readFile } from 'node:fs/promises';
import { setTimeout as sleep } from 'node:timers/promises';
import { fileURLToPath } from 'node:url';

const container = process.argv[2];
const origin = new URL(process.env.PIXSHAR_TEST_API ?? '');
const database = new URL(process.env.DATABASE_URL);
const databaseName = database.pathname.slice(1);
assert.match(databaseName, /^pixshar(?:_go_worker_[a-z0-9_]+)?$/);
const workerPort = Number(process.env.PIXSHAR_FIXTURE_WORKER_METRICS_PORT);
assert.ok(process.env.PIXSHAR_FIXTURE_PATH, 'Source the disposable fixture environment');
assert.ok(/^pixshar-[a-z0-9-]+-postgres-1$/.test(container));
assert.ok(['localhost', '127.0.0.1'].includes(origin.hostname));
assert.ok(workerPort > 1024);
const native =
    process.env.PIXSHAR_REHEARSAL_BINARY ?? fileURLToPath(new URL('../target/debug/pixshar-rust', import.meta.url));
const root = process.env.PIXSHAR_REHEARSAL_ROOT ?? fileURLToPath(new URL('../', import.meta.url));

function sql(statement) {
    return execFileSync(
        'docker',
        ['exec', container, 'psql', '-v', 'ON_ERROR_STOP=1', '-U', 'pixshar', '-d', databaseName, '-Atc', statement],
        { encoding: 'utf8' },
    ).trim();
}

const publishedPort = execFileSync('docker', ['port', container, '5432/tcp'], {
    encoding: 'utf8',
}).trim();
assert.equal(
    publishedPort,
    `127.0.0.1:${database.port}`,
    'The container and web fixture must use the same local database',
);

function consoleCommand(...args) {
    return execFileSync(native, args, { cwd: root, encoding: 'utf8' }).trim();
}

const password = 'worker-rehearsal';
const slug = `worker-rehearsal-${Date.now()}`;
const bytes = await readFile(new URL('../../tests/fixtures/media/parity.png', import.meta.url));

async function request(path, { method = 'GET', data, cookie } = {}) {
    const headers = { origin: origin.origin, 'Content-Type': 'application/json' };
    if (cookie) headers.cookie = cookie;
    return fetch(new URL(path, origin), {
        method,
        headers,
        body: data === undefined ? undefined : JSON.stringify(data),
        signal: AbortSignal.timeout(10_000),
    });
}

async function until(description, check) {
    for (let retry = 0; retry < 60; retry++) {
        if (await check()) return;
        await sleep(500);
    }
    throw new Error(description);
}

async function startWorker(port) {
    const worker = spawn(native, ['pixshar:work'], {
        cwd: root,
        env: { ...process.env, PIXSHAR_METRICS_PORT: String(port || '') },
        stdio: 'inherit',
    });
    openWorkers.add(worker);
    if (port) {
        await until(
            'Worker health was unavailable',
            async () =>
                await fetch(`http://127.0.0.1:${port}/health`).then(
                    (r) => r.ok,
                    () => false,
                ),
        );
    }
    return worker;
}

async function stopWorker(worker, signal) {
    if (worker.exitCode !== null || worker.signalCode !== null) return;
    const stopped = once(worker, 'exit');
    worker.kill(signal);
    await stopped;
    openWorkers.delete(worker);
}

function ids(value) {
    assert.match(value, /^[a-z0-9]+$/);
    return value;
}

const openWorkers = new Set();
const signedIn = await request('/api/auth/sign-in/email', {
    method: 'POST',
    data: { email: process.env.ADMIN_EMAIL, password: process.env.ADMIN_PASSWORD },
});
assert.equal(signedIn.status, 200);
const admin = signedIn.headers
    .getSetCookie()
    .map((header) => header.split(';')[0])
    .join('; ');
const created = await request('/api/events', {
    method: 'POST',
    cookie: admin,
    data: { slug, name: 'Worker rehearsal', password },
});
assert.equal(created.status, 201);
const event = ids((await created.json()).id);
const photoPrefix = `/api/upload/events/${event}/photos`;
const archivePrefix = `/api/events/${event}/download`;

async function initialize(body) {
    const fileHash = createHash('sha256').update(body).digest('hex');
    const response = await request(photoPrefix + '/init', {
        method: 'POST',
        cookie: admin,
        data: {
            files: [
                {
                    fileHash,
                    ext: 'png',
                    fileName: 'synthetic.png',
                    contentType: 'image/png',
                    size: body.length,
                },
            ],
        },
    });
    assert.equal(response.status, 200);
    const [photo] = (await response.json()).photos;
    ids(photo.id);
    const upload = await fetch(photo.uploadUrl, {
        method: 'PUT',
        headers: { 'content-type': 'image/png' },
        body,
    });
    assert.equal(upload.status, 200);
    return photo.id;
}

try {
    assert.ok(
        sql("SELECT to_regclass('pgboss.job') IS NOT NULL") === 't',
        'Load the old pg-boss schema into this disposable rehearsal first',
    );
    const queued = await initialize(bytes);
    const invalid = await initialize(Buffer.from('invalid image fixture'));
    const abandoned = await initialize(Buffer.concat([bytes, Buffer.of(17)]));
    const finished = await request(photoPrefix + '/complete', {
        method: 'POST',
        cookie: admin,
        data: { photoIds: [invalid] },
    });
    assert.equal(finished.status, 202);

    // Simulate rows that were committed before the old processes were drained.
    const credentials = {
        accessKeyId: process.env.S3_ACCESS_KEY,
        secretAccessKey: process.env.S3_SECRET_KEY,
    };
    const s3 = new S3Client({
        endpoint: process.env.S3_ENDPOINT,
        region: process.env.S3_REGION,
        forcePathStyle: true,
        credentials,
    });
    const original = `${event}/${queued}/original.png`;
    await s3.send(
        new PutObjectCommand({
            Bucket: process.env.S3_BUCKET,
            Key: original,
            Body: bytes,
            ContentType: 'image/png',
        }),
    );
    sql(`INSERT INTO pgboss.job (name, data, state, retry_count, start_after)
    VALUES ('photo-resize', '{"photoId":"${queued}"}', 'retry', 1, now() - interval '1 minute');
    UPDATE photo SET "originalKey" = '${original}', native_upload_key = NULL, native_probe_at = NULL WHERE id = '${queued}';
    INSERT INTO download_job (id, "eventId", quality, status, "createdAt", "updatedAt")
    VALUES ('rehearsalarchive${event}', '${event}', 'ORIGINAL', 'BUILDING', now(), now());`);
    assert.match(
        consoleCommand('pixshar:adopt-legacy-jobs', '--legacy-drained'),
        /Adopted 1 photo deliveries and 1 interrupted archive builds/,
    );
    assert.match(
        consoleCommand('pixshar:adopt-legacy-jobs', '--legacy-drained'),
        /Adopted 0 photo deliveries and 0 interrupted archive builds/,
    );
    assert.equal(sql(`SELECT attempts FROM photo WHERE id = '${queued}'`), '1');

    const first = await startWorker(workerPort);
    await until(
        'The native worker did not adopt the queued/abandoned upload and reject the invalid image',
        () =>
            sql(`SELECT count(*) FROM photo WHERE "eventId" = '${event}' AND status IN ('PROCESSED','FAILED')`) === '3',
    );
    assert.equal(sql(`SELECT status FROM photo WHERE id = '${invalid}'`), 'FAILED');
    assert.equal(sql(`SELECT status FROM photo WHERE id = '${abandoned}'`), 'PROCESSED');
    assert.equal(sql(`SELECT attempts FROM photo WHERE id = '${queued}'`), '2');
    await until(
        'Archives did not publish',
        () => sql(`SELECT count(*) FROM download_job WHERE "eventId" = '${event}' AND status = 'READY'`) === '2',
    );
    await stopWorker(first, 'SIGKILL');

    const rebuild = await request(archivePrefix + '/rebuild-all?quality=ORIGINAL', {
        method: 'POST',
        cookie: admin,
    });
    assert.equal(rebuild.status, 200);
    const cancel = await request(archivePrefix + '/cancel?quality=ORIGINAL', {
        method: 'POST',
        cookie: admin,
    });
    assert.equal(cancel.status, 200);
    assert.equal(
        (await (await request(archivePrefix + '/status?quality=ORIGINAL', { cookie: admin })).json()).status,
        'CANCELLED',
    );
    await request(archivePrefix + '/rebuild-all?quality=ORIGINAL', { method: 'POST', cookie: admin });

    const retry = await request(`/api/events/${event}/photos/retry`, {
        method: 'POST',
        cookie: admin,
    });
    assert.deepEqual(await retry.json(), { success: true, requeued: 1 });
    assert.equal(sql(`SELECT attempts FROM photo WHERE id = '${invalid}'`), '0');

    // Model the durable rows a process death leaves after claiming and before publishing.
    sql(`UPDATE photo SET status = 'PROCESSING', native_claim = 'dead-photo-claim',
      native_lease_until = now() - interval '1 minute' WHERE id = '${invalid}';
    UPDATE download_job SET status = 'BUILDING', native_claim = 'dead-archive-claim',
      native_lease_until = now() - interval '1 minute' WHERE "eventId" = '${event}' AND quality = 'ORIGINAL';`);
    const second = await startWorker(workerPort);
    const replica = await startWorker(0);
    await until(
        'Stale archive lease did not publish a second generation',
        () =>
            sql(`SELECT min(generation) FROM download_archive_part WHERE "jobId" = 'rehearsalarchive${event}'`) === '2',
    );
    await until(
        'Invalid retry did not settle again',
        () => sql(`SELECT status || ':' || attempts FROM photo WHERE id = '${invalid}'`) === 'FAILED:1',
    );
    assert.equal(
        sql(`SELECT count(*) FROM download_archive_part WHERE "jobId" = 'rehearsalarchive${event}' AND generation > 2`),
        '0',
    );
    console.log(
        'Legacy adoption, abandoned upload, terminal retry, forced termination, lease recovery, replica fencing and cancel passed.',
    );

    sql(`UPDATE photo SET "placeholderDataUrl" = NULL WHERE id = '${queued}'`);
    const backfill = await request('/api/admin/backfill/start', { method: 'POST', cookie: admin });
    assert.equal(backfill.status, 200);
    assert.match(backfill.headers.get('content-type'), /^text\/event-stream/);
    const frames = (await backfill.text())
        .split('\n')
        .filter((line) => line.startsWith('data: {'))
        .map((line) => JSON.parse(line.slice(6)));
    assert.deepEqual(frames.at(-1), { total: 1, processed: 1, done: true });
    assert.equal(
        sql(`SELECT "placeholderDataUrl" LIKE 'data:image/jpeg;base64,%' FROM photo WHERE id = '${queued}'`),
        't',
    );

    const locks = await Promise.all(
        [0, 1].map(() => request(archivePrefix + '/status/stream?quality=ORIGINAL', { cookie: admin })),
    );
    for (const stream of locks) {
        assert.equal(stream.status, 200);
        const reader = stream.body.getReader();
        let frames = '';
        while (!frames.includes('event: download-status')) {
            const item = await reader.read();
            assert.equal(item.done, false);
            frames += Buffer.from(item.value).toString();
        }
        assert.match(frames, /event: keep-alive/);
        await reader.cancel();
    }
    console.log('Real backfill SSE, generated thumbnail placeholder and multiple archive subscriptions passed.');
    await stopWorker(replica, 'SIGTERM');
    await stopWorker(second, 'SIGTERM');
} finally {
    for (const worker of openWorkers) await stopWorker(worker, 'SIGTERM');
    await request(`/api/events/${event}`, { method: 'DELETE', cookie: admin });
}
