"use client";

import { useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { useTranslations } from "next-intl";
import { Button, HStack, Progress, Spinner } from "@chakra-ui/react";

type DownloadStatus =
  | "NONE"
  | "DEBOUNCING"
  | "QUEUED"
  | "BUILDING"
  | "READY"
  | "FAILED"
  | "CANCELLED";

interface ArchivePart {
  index: number;
  url: string | null;
  sizeBytes: number;
}

export interface DownloadState {
  status: DownloadStatus;
  parts?: ArchivePart[];
  partCount?: number;
  totalSizeBytes?: number;
  photoCount?: number;
  processedPhotos?: number;
  uploadProgress?: number;
  message?: string;
  debounceUntil?: string;
  building?: boolean;
}

/** Shared chrome for every state of the button — only colors/cursor differ. */
const buttonBase = {
  variant: "outline",
  h: "38px",
  px: "14px",
  gap: "6px",
  borderRadius: "control",
  borderColor: "border",
  bg: "surface",
  fontSize: "13.5px",
  fontWeight: "500",
} as const;

function DownloadIcon() {
  return (
    <svg
      width="15"
      height="15"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
    >
      <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path>
      <polyline points="7 10 12 15 17 10"></polyline>
      <line x1="12" y1="15" x2="12" y2="3"></line>
    </svg>
  );
}

export default function DownloadButton({
  slug,
  eventId,
  photoCount,
  archive,
  emptyState = "empty",
}: {
  slug: string;
  eventId?: string;
  photoCount?: number;
  /** The page's own copy of the archive state, null until it loads. Omit it to stream the state here. */
  archive?: DownloadState | null;
  emptyState?: "empty" | "processing" | "no-downloads";
}) {
  const t = useTranslations("download.button");
  const router = useRouter();
  const [streamed, setStreamed] = useState<DownloadState | null>(null);
  const state = archive === undefined ? streamed : archive;
  const ownStream = archive === undefined;
  const isEmpty = photoCount === 0;
  const streamURL = eventId
    ? `/api/events/${eventId}/download/status/stream?quality=DISPLAY`
    : `/api/gallery/${slug}/download/stream`;
  const downloadPage = eventId ? `/admin/events/${eventId}/download` : `/gallery/${slug}/download`;

  useEffect(() => {
    if (isEmpty || !ownStream) return;
    const es = new EventSource(streamURL, { withCredentials: true });
    es.addEventListener("download-status", (e) => {
      const data: DownloadState = JSON.parse(e.data);
      setStreamed(data);
      // Owners can rebuild or cancel ZIPs from this page, so keep watching their state.
      if (!eventId && ((data.status === "READY" && !data.building) || data.status === "FAILED")) {
        es.close();
      }
    });
    return () => es.close();
  }, [streamURL, eventId, isEmpty, ownStream]);

  if (isEmpty) {
    const emptyLabel =
      emptyState === "processing"
        ? t("processingPhotos")
        : emptyState === "no-downloads"
          ? t("noDownloadsReady")
          : t("noPhotos");
    return (
      <Button {...buttonBase} disabled color="fgSubtle" opacity={0.7} cursor="not-allowed">
        {emptyState === "processing" ? (
          <Spinner size="sm" borderWidth="2.2px" color="currentColor" />
        ) : (
          <DownloadIcon />
        )}
        {emptyLabel}
      </Button>
    );
  }

  if (!state) {
    return (
      <Button {...buttonBase} disabled color="fgSubtle" opacity={0.7} cursor="not-allowed">
        <DownloadIcon />
        {t("downloadAll")}
      </Button>
    );
  }

  // Even a single ZIP goes through the chooser so people can pick its quality.
  const partCount = state.parts?.length ?? state.partCount ?? 0;
  if (state.status === "READY" && partCount > 0) {
    const total = state.totalSizeBytes ?? state.parts?.reduce((s, p) => s + p.sizeBytes, 0) ?? 0;
    const label =
      partCount > 1
        ? t("multiPartTitle", { count: partCount, size: formatBytes(total) })
        : total
          ? t("downloadAllSize", { size: formatBytes(total) })
          : t("downloadAll");
    return (
      <Button
        {...buttonBase}
        onClick={() => router.push(downloadPage)}
        color="fg"
        transition="background .15s"
        _hover={{ bg: "bg" }}
      >
        <DownloadIcon />
        {label}
      </Button>
    );
  }

  if (state.status === "BUILDING" && state.photoCount && state.photoCount > 0) {
    const isUploading = state.processedPhotos === -1;
    const pct = isUploading
      ? (state.uploadProgress ?? 0)
      : Math.round(((state.processedPhotos ?? 0) / state.photoCount) * 100);
    const label = isUploading ? t("uploadingS3", { pct }) : t("buildingPct", { pct });
    return (
      <Button
        {...buttonBase}
        disabled
        color="fgMuted"
        opacity={0.9}
        cursor="default"
        position="relative"
        overflow="hidden"
      >
        <Progress.Root value={pct} position="absolute" inset="0" shape="square">
          <Progress.Track h="100%" bg="transparent">
            <Progress.Range bg="accent.50" transition="width .5s ease" />
          </Progress.Track>
        </Progress.Root>
        <HStack position="relative" zIndex={1} gap="6px">
          <Spinner size="sm" borderWidth="2.2px" color="currentColor" />
          {label}
        </HStack>
      </Button>
    );
  }

  const label = labelFor(t, state.status);
  const unavailable = state.status === "FAILED" || state.status === "CANCELLED";

  return (
    <Button
      {...buttonBase}
      disabled={eventId !== undefined || unavailable}
      bg={unavailable ? "red.50" : "surface"}
      color={unavailable ? "danger" : "fgMuted"}
      cursor={unavailable ? "not-allowed" : "default"}
      opacity={0.8}
      transition="background .15s"
    >
      {state.status === "BUILDING" ? (
        <Spinner size="sm" borderWidth="2.2px" color="currentColor" />
      ) : (
        <DownloadIcon />
      )}
      {label}
    </Button>
  );
}

function labelFor(
  t: ReturnType<typeof useTranslations<"download.button">>,
  status: DownloadStatus,
): string {
  switch (status) {
    case "NONE":
      return t("preparing");
    case "DEBOUNCING":
      return t("waitingUploads");
    case "QUEUED":
    case "BUILDING":
      return t("building");
    case "FAILED":
    case "CANCELLED":
      return t("unavailable");
    default:
      return t("downloadAll");
  }
}

function formatBytes(bytes: number): string {
  if (bytes === 0) return "0 B";
  const k = 1024;
  const sizes = ["B", "KB", "MB", "GB"];
  const i = Math.floor(Math.log(bytes) / Math.log(k));
  return parseFloat((bytes / Math.pow(k, i)).toFixed(1)) + " " + sizes[i];
}
