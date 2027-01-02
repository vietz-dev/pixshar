// Client side of the direct-to-S3 presigned upload + dedup flow.
//
// Pipeline per batch:
//   1. SHA-256 each file in the browser (dedup key).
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
  /** Bytes sent since the last call; a file's first call reports 0 as its transfer starts. */
  onSent: (bytes: number) => void;
  /** Seconds until a refused upload start is tried again; 0 once the wait is over. */
  onWait: (seconds: number) => void;
  shouldAbort?: () => boolean;
  batchSize?: number;
}

// A retry continues the upload a file was first sent in, so photos that failed rejoin the others.
const uploadIds = new WeakMap<File, string>();

function fileExt(file: File): string {
  const dot = file.name.lastIndexOf(".");
  return dot < 0 ? "" : file.name.slice(dot + 1).toLowerCase();
}

// The content type used for BOTH the init request and the PUT header — they must
// match exactly or S3 rejects the presigned signature.
export function fileContentType(file: File): string {
  if (file.type && ALLOWED_MIME.has(file.type)) return file.type;
  return MIME_BY_EXT[fileExt(file)] || "image/jpeg";
}

export type FileRefusal = "type" | "size" | "empty" | "extension";

/** Why a chosen file cannot be uploaded. Callers ask before it enters their queue. */
export function fileRefusal(file: File): FileRefusal | null {
  if (file.size === 0) return "empty";
  const ext = fileExt(file);
  if (!ext) return "extension";
  // Some systems report no type for HEIC, so its extension has to do.
  const isPhoto = file.type ? ALLOWED_MIME.has(file.type) : Object.hasOwn(MIME_BY_EXT, ext);
  if (!isPhoto) return "type";
  return file.size > MAX_FILE_SIZE ? "size" : null;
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
  onProgress: (loaded: number) => void,
): Promise<number> {
  return new Promise((resolve) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", uploadUrl);
    xhr.setRequestHeader("Content-Type", contentType);
    if (singleUse) xhr.setRequestHeader("If-None-Match", "*");
    xhr.upload.onprogress = (e) => onProgress(e.loaded);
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
  const { items, initUrl, completeUrl, photographerName, onStatus, onSent, onWait, shouldAbort } =
    opts;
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

  // 1. Hash (bounded concurrency).
  const hashed = await mapPool(items, batchSize, async (it) => ({
    it,
    meta: {
      fileName: it.file.name,
      ext: fileExt(it.file),
      contentType: fileContentType(it.file),
      size: it.file.size,
      fileHash: await sha256HexFile(it.file),
    },
  }));

  for (let rest = hashed; rest.length > 0 && !shouldAbort?.();) {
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

  async function reserve(batch: typeof hashed) {
    // 2. Init — server dedups and returns URLs for the files that need uploading.
    const init = () =>
      fetch(initUrl, {
        method: "POST",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          files: batch.map((v) => v.meta),
          uploadId: uploadIds.get(batch[0].it.file),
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
      const v = batch[i];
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

  async function renew(batch: typeof hashed) {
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

  async function uploadBatch(hashedBatch: typeof hashed) {
    const fresh = await reserve(hashedBatch);
    const staged: typeof fresh = [];

    async function send(b: (typeof fresh)[number], canRenew: boolean) {
      const { uid, file } = b.it;
      onStatus(uid, "uploading", 0);
      onSent(0);
      let sent = 0;
      const status = await putToS3(file, b.uploadUrl, b.contentType, b.singleUse, (loaded) => {
        onSent(loaded - sent);
        sent = loaded;
        onStatus(uid, "uploading", Math.round((loaded / file.size) * 100));
      }).catch(() => 0);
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
