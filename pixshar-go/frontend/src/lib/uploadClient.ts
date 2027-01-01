// Client side of the direct-to-S3 presigned upload + dedup flow.
//
// Pipeline per batch:
//   1. SHA-256 each file in the browser (dedup key) + validate size/type.
//   2. POST {initUrl} with the file metadata → server dedups and returns a
//      presigned PUT URL for every file that still needs uploading.
//   3. PUT the bytes straight to S3 (never through the API), with progress.
//   4. POST {completeUrl} with the ids that landed → server starts processing.

import { retryAfterSeconds } from "./retryAfter";

const MAX_FILE_SIZE = 50 * 1024 * 1024; // Must match the API's maxPhotoBytes.
const RENEW_BEFORE_MS = 5_000;
const ALLOWED_MIME = new Set(["image/jpeg", "image/png", "image/webp", "image/heic", "image/heif"]);
const MIME_BY_EXT: Record<string, string> = {
  jpg: "image/jpeg",
  jpeg: "image/jpeg",
  png: "image/png",
  webp: "image/webp",
  heic: "image/heic",
  heif: "image/heif",
};

export type ItemStatus = "queued" | "uploading" | "staged" | "done" | "error" | "skipped";

export class GuestNameRequiredError extends Error {}

export type UploadBlock = "quota" | "staging" | "reconciling" | "inactive" | "session" | "payment";

export class UploadBlockedError extends Error {
  constructor(public readonly reason: UploadBlock) {
    super(reason);
  }
}

const UPLOAD_BLOCKS: Partial<Record<string, UploadBlock>> = {
  ALBUM_QUOTA_FULL: "quota",
  ALBUM_STAGING_FULL: "staging",
  ALBUM_RECONCILING: "reconciling",
  ALBUM_INACTIVE: "inactive",
  ALBUM_PAYMENT_HOLD: "payment",
};

async function requireUploadAccepted(response: Response, failure: string) {
  if (response.ok) return;
  const { code } = (await response.json().catch(() => ({}))) as { code?: string };
  if (code === "GUEST_NAME_REQUIRED") throw new GuestNameRequiredError();
  const block = code && Object.hasOwn(UPLOAD_BLOCKS, code) ? UPLOAD_BLOCKS[code] : undefined;
  if (block) throw new UploadBlockedError(block);
  if (response.status === 401) throw new UploadBlockedError("session");
  throw new Error(failure);
}

export interface UploadFileItem {
  uid: string;
  file: File;
}

export interface PresignedUploadOptions {
  items: UploadFileItem[];
  initUrl: string;
  completeUrl: string;
  photographerName?: string;
  onStatus: (uid: string, status: ItemStatus, progress?: number) => void;
  /** Seconds until a refused upload start is tried again; 0 once the wait is over. */
  onWait: (seconds: number) => void;
  shouldAbort?: () => boolean;
  batchSize?: number;
}

// A retry continues the upload a file was first sent in, so photos that failed rejoin the others.
const uploadIds = new WeakMap<File, string>();

function fileExt(file: File): string {
  return file.name.split(".").pop()?.toLowerCase() || "jpg";
}

// The content type used for BOTH the init request and the PUT header — they must
// match exactly or S3 rejects the presigned signature.
export function fileContentType(file: File): string {
  if (file.type && ALLOWED_MIME.has(file.type)) return file.type;
  return MIME_BY_EXT[fileExt(file)] || "image/jpeg";
}

export function validateFile(file: File): string | null {
  if (file.size > MAX_FILE_SIZE) return `"${file.name}" exceeds the 50MB limit`;
  if (file.type && !ALLOWED_MIME.has(file.type)) {
    return `"${file.name}" is not a supported image type`;
  }
  return null;
}

export async function sha256HexFile(file: File): Promise<string> {
  const buf = await file.arrayBuffer();
  const digest = await crypto.subtle.digest("SHA-256", buf);
  return Array.from(new Uint8Array(digest))
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("");
}

// Hash files with bounded concurrency so a 100-file batch doesn't read every
// ArrayBuffer into memory at once.
async function mapPool<T, R>(items: T[], limit: number, fn: (item: T) => Promise<R>): Promise<R[]> {
  const out = new Array<R>(items.length);
  let i = 0;
  async function worker() {
    while (i < items.length) {
      const idx = i++;
      out[idx] = await fn(items[idx]);
    }
  }
  await Promise.all(Array.from({ length: Math.min(limit, items.length) }, worker));
  return out;
}

function signedExpiry(uploadUrl: string): number {
  const params = new URL(uploadUrl).searchParams;
  const signedAt = params.get("X-Amz-Date") ?? "";
  const lifetime = params.get("X-Amz-Expires");
  const iso = signedAt.replace(
    /^(\d{4})(\d{2})(\d{2})T(\d{2})(\d{2})(\d{2})Z$/,
    "$1-$2-$3T$4:$5:$6Z",
  );
  return lifetime ? Date.parse(iso) + Number(lifetime) * 1_000 : NaN;
}

function putToS3(
  file: File,
  uploadUrl: string,
  contentType: string,
  singleUse: boolean,
  onProgress: (pct: number) => void,
): Promise<number> {
  return new Promise((resolve) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", uploadUrl);
    xhr.setRequestHeader("Content-Type", contentType);
    if (singleUse) xhr.setRequestHeader("If-None-Match", "*");
    xhr.upload.onprogress = (e) => {
      if (e.lengthComputable) onProgress(Math.round((e.loaded / e.total) * 100));
    };
    xhr.onloadend = () => resolve(xhr.status);
    xhr.send(file);
  });
}

interface InitResult {
  fileHash: string;
  duplicate: boolean;
  status: "PENDING" | "DUPLICATE";
  id: string | null;
  uploadUrl?: string;
  contentType?: string;
  uploadToken?: string;
  singleUse?: boolean;
}

export async function presignedUpload(opts: PresignedUploadOptions): Promise<void> {
  const { items, initUrl, completeUrl, photographerName, onStatus, onWait, shouldAbort } = opts;
  const batchSize = opts.batchSize ?? 4;
  if (items.length === 0) return;

  if (typeof crypto === "undefined" || !crypto.subtle) {
    // Hashing requires a secure context (HTTPS or localhost).
    for (const it of items) onStatus(it.uid, "error");
    throw new Error("Secure context required for uploads (HTTPS or localhost).");
  }

  const newUploadId = crypto.randomUUID();
  for (const { file } of items) {
    if (!uploadIds.has(file)) uploadIds.set(file, newUploadId);
  }

  // 1. Validate + hash (bounded concurrency). Build metadata aligned with items.
  const metas = await mapPool(items, batchSize, async (it) => {
    const err = validateFile(it.file);
    if (err) {
      onStatus(it.uid, "error");
      return null;
    }
    const contentType = fileContentType(it.file);
    return {
      fileName: it.file.name,
      ext: fileExt(it.file),
      contentType,
      size: it.file.size,
      fileHash: await sha256HexFile(it.file),
    };
  });

  // Only files that passed validation go to the server (index-aligned subset).
  const valid = items
    .map((it, i) => ({ it, meta: metas[i] }))
    .filter(
      (x): x is { it: UploadFileItem; meta: NonNullable<(typeof metas)[number]> } =>
        x.meta !== null,
    );

  if (valid.length === 0) return;

  for (let rest = valid; rest.length > 0 && !shouldAbort?.();) {
    const uploadId = uploadIds.get(rest[0].it.file);
    const batch = new Set(
      rest.filter(({ it }) => uploadIds.get(it.file) === uploadId).slice(0, 200),
    );
    await uploadBatch([...batch]);
    rest = rest.filter((entry) => !batch.has(entry));
  }

  async function waitToRetry(refusal: Response) {
    const seconds = retryAfterSeconds(refusal);
    // Background tabs throttle timers, so measure against the clock instead of counting ticks.
    const until = Date.now() + seconds * 1_000;
    for (let left = until - Date.now(); left > 0 && !shouldAbort?.(); left = until - Date.now()) {
      onWait(Math.ceil(left / 1_000));
      await new Promise((resolve) => setTimeout(resolve, Math.min(left, 1_000)));
    }
    onWait(0);
  }

  async function reserve(validBatch: typeof valid) {
    // 2. Init — server dedups and returns URLs for the files that need uploading.
    const init = () =>
      fetch(initUrl, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          files: validBatch.map((v) => v.meta),
          uploadId: uploadIds.get(validBatch[0].it.file),
          ...(photographerName ? { photographerName } : {}),
        }),
      });
    let res = await init();
    while (res.status === 429) {
      await waitToRetry(res);
      if (shouldAbort?.()) return [];
      res = await init();
    }
    await requireUploadAccepted(res, "Upload init failed");
    // The signing clock may differ from the browser's clock.
    const serverTime = Date.parse(res.headers.get("Date") ?? "");
    const clockOffset = Number.isFinite(serverTime) ? Date.now() - serverTime : 0;
    const { photos } = (await res.json()) as { photos: InitResult[] };

    // Results are index-aligned with the files we sent.
    return photos.flatMap((r, i) => {
      const v = validBatch[i];
      if (!v) return [];
      if (r.duplicate || !r.uploadUrl || !r.id) {
        onStatus(v.it.uid, "skipped");
        return [];
      }
      return [
        {
          ...v,
          uploadUrl: r.uploadUrl,
          expiresAt: signedExpiry(r.uploadUrl) + clockOffset,
          contentType: r.contentType ?? v.meta.contentType,
          id: r.id,
          uploadToken: r.uploadToken,
          singleUse: r.singleUse ?? false,
        },
      ];
    });
  }

  async function renew(batch: typeof valid) {
    if (batch.length === 0 || shouldAbort?.()) return [];
    try {
      return await reserve(batch);
    } catch (error) {
      if (error instanceof GuestNameRequiredError || error instanceof UploadBlockedError)
        throw error;
      for (const { it } of batch) onStatus(it.uid, "error", 0);
      return [];
    }
  }

  async function uploadBatch(validBatch: typeof valid) {
    const fresh = await reserve(validBatch);
    const staged: typeof fresh = [];

    async function send(b: (typeof fresh)[number], canRenew: boolean) {
      const { uid, file } = b.it;
      onStatus(uid, "uploading", 0);
      const status = await putToS3(file, b.uploadUrl, b.contentType, b.singleUse, (pct) =>
        onStatus(uid, "uploading", pct),
      ).catch(() => 0);
      if (status >= 200 && status < 300) {
        onStatus(uid, "staged", 100);
        staged.push(b);
        return null;
      }
      // Some stores omit CORS headers on expiry, so the browser cannot expose the 403.
      if (
        canRenew &&
        (status === 403 || (status === 0 && b.expiresAt <= Date.now() + RENEW_BEFORE_MS))
      ) {
        onStatus(uid, "queued", 0);
        return b;
      }
      onStatus(uid, "error", 0);
      return null;
    }

    let transferFailure: { error: unknown } | undefined;
    try {
      for (let idx = 0; idx < fresh.length && !shouldAbort?.(); idx += batchSize) {
        const batch = fresh.slice(idx, idx + batchSize);
        const cutoff = Date.now() + RENEW_BEFORE_MS;
        const stale = batch.filter((b) => b.expiresAt <= cutoff);
        // Refresh only the imminent PUTs so later links don't spend their new lifetime in the queue.
        const ready = batch.filter((b) => !stale.includes(b)).concat(await renew(stale));
        if (shouldAbort?.()) break;
        const results = await Promise.all(ready.map((b) => send(b, true)));
        const renewed = await renew(results.filter((b) => b !== null));
        if (shouldAbort?.()) break;
        await Promise.all(renewed.map((b) => send(b, false)));
      }
    } catch (error) {
      transferFailure = { error };
    }
    // A late renewal rejection must not leave successful PUTs unconfirmed.
    if (staged.length > 0) {
      const [first] = staged;
      const response = await fetch(completeUrl, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          photoIds: staged.map(({ id }) => id),
          ...(staged.length === 1 && first.uploadToken
            ? { uploadTokens: { [first.id]: first.uploadToken } }
            : {}),
        }),
      }).catch(() => undefined);
      if (response?.status === 401) throw new UploadBlockedError("session");
      // A lost or temporary completion response leaves the original PUT available to the recovery probe.
      if (response && response.status < 500 && response.status !== 408 && response.status !== 429) {
        try {
          await requireUploadAccepted(response, "Upload completion refused");
        } catch (error) {
          for (const { it } of staged) onStatus(it.uid, "error", 0);
          throw error;
        }
        for (const { it } of staged) onStatus(it.uid, "done", 100);
      }
    }
    if (transferFailure) throw transferFailure.error;
  }
}
