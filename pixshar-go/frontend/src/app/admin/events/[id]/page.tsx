"use client";

import { useEffect, useState, useCallback, useRef, useMemo } from "react";
import { useParams, useRouter } from "next/navigation";
import { usePage } from "@inertiajs/react";
import PurchaseOffer from "@/components/PurchaseOffer";
import { toaster } from "@/components/ui/toaster";
import { albumErrorMessage } from "@/lib/albumErrorMessage";
import { slugify } from "@/lib/slugify";
import { useTranslations } from "next-intl";
import {
  Alert,
  Badge,
  Box,
  Button,
  Card,
  Checkbox,
  chakra,
  Dialog,
  Field,
  Flex,
  Heading,
  Input,
  Link,
  Portal,
  Progress,
  Text,
} from "@chakra-ui/react";
import { EVENT_STATUS_PALETTE } from "../../page";
import { FilterChip, FilterChipCount } from "../../../../components/ui/filter-chip";
import PhotoGrid from "../../../../components/PhotoGrid";
import Lightbox, { photoBeside } from "../../../../components/Lightbox";
import DownloadButton from "../../../../components/DownloadButton";
import DownloadPanel, {
  type AlbumArchive,
  type AlbumArchives,
} from "../../../../components/DownloadPanel";
import AlertDialog from "@/components/AlertDialog";
import AlbumDetailsDialog, { type AlbumDetails } from "@/components/AlbumDetailsDialog";
import RefusedFiles, { selectFiles, type RefusedFile } from "../../../../components/RefusedFiles";
import UploadTray, {
  markCancelledUploads,
  type UploadItem,
  type UploadPhase,
} from "../../../../components/UploadTray";
import { useUploadGuard } from "../../../../components/useUploadGuard";
import {
  UploadBlockedError,
  presignedUpload,
  type UploadBlock,
} from "../../../../lib/uploadClient";
import { byAlbumOrder } from "../../../../lib/photoOrder";
import { useTransferSpeed } from "../../../../lib/useTransferSpeed";

// Deleting takes up to three storage calls per photo, and the server gives up on a request after 30 seconds.
const PHOTOS_PER_REQUEST = 200;

interface Photo {
  id: string;
  photographerName: string | null;
  originalKey: string;
  displayKey: string;
  thumbKey: string;
  thumbUrl: string;
  displayUrl: string;
  status: string;
  uploadedBy: string;
  createdAt: string;
  uploadPosition: number;
  placeholderDataUrl: string | null;
}

interface EventDetail {
  id: string;
  slug: string;
  name: string;
  description: string | null;
  password: string | null;
  status: string;
  guestNameRequired: boolean;
  createdAt: string;
  photos: Photo[];
  accessState?: "pending" | "expired";
}

interface PaymentState {
  status: "not_started" | "pending" | "paid" | "failed" | "cancelled" | "refunded" | "disputed";
  reviewRequired: boolean;
  checkoutAvailable: boolean;
  receiptAvailable: boolean;
  supportEmail: string;
}

interface Entitlement {
  originalBytes: number;
  usedOriginalBytes: number;
  uploadBlocked: boolean;
  paymentHold: boolean;
  paidAt: string | null;
  expiresAt: string | null;
}

function formatBytes(bytes: number): string {
  const units = ["B", "KB", "MB", "GB"];
  let value = bytes;
  let unit = 0;
  while (value >= 1000 && unit < units.length - 1) {
    value /= 1000;
    unit++;
  }
  return `${new Intl.NumberFormat(undefined, { maximumFractionDigits: 2 }).format(value)} ${units[unit]}`;
}

export default function EventDetailPage() {
  const { testCheckout } = usePage<{ testCheckout?: boolean }>().props;
  const t = useTranslations("admin.eventDetail");
  const tFields = useTranslations("admin.albumFields");
  const tEvents = useTranslations("admin.events");
  const tCommon = useTranslations("common");
  const tUploadBlock = useTranslations("upload.blocked");
  const params = useParams();
  const id = params.id as string;
  const router = useRouter();
  const [event, setEvent] = useState<EventDetail | null>(null);
  const [entitlement, setEntitlement] = useState<Entitlement | null>(null);
  const [entitlementError, setEntitlementError] = useState(false);
  const [paymentResult, setPaymentResult] = useState<{
    eventId: string;
    value: PaymentState | null;
    error: boolean;
  } | null>(null);
  const payment = paymentResult?.eventId === id ? paymentResult.value : null;
  const paymentError = paymentResult?.eventId === id && paymentResult.error;
  const [refreshingPayment, setRefreshingPayment] = useState(false);
  const [startingCheckout, setStartingCheckout] = useState(false);
  const [checkoutError, setCheckoutError] = useState(false);
  const [loadingReceipt, setLoadingReceipt] = useState(false);
  const [receiptResult, setReceiptResult] = useState<{
    eventId: string;
    url: string | null;
    error: boolean;
  } | null>(null);
  const [quotaRevision, setQuotaRevision] = useState(0);
  const [now, setNow] = useState(() => Date.now());
  const [loading, setLoading] = useState(true);
  const [loadFailure, setLoadFailure] = useState<"missing" | "failed" | null>(null);

  const [error, setError] = useState("");
  const [uploadStatus, setUploadStatus] = useState({
    pending: 0,
    processed: 0,
    failed: 0,
    canRetryFailed: false,
    total: 0,
  });
  const [retryingFailed, setRetryingFailed] = useState(false);
  const [removeFailedOpen, setRemoveFailedOpen] = useState(false);
  const [removingFailed, setRemovingFailed] = useState(false);
  const [openPhotoId, setOpenPhotoId] = useState<string | null>(null);
  const [copied, setCopied] = useState(false);
  const [inviteCopied, setInviteCopied] = useState(false);
  const [qrOpen, setQrOpen] = useState(false);
  const [qrLoaded, setQrLoaded] = useState(false);
  const [publishing, setPublishing] = useState(false);
  const [savingGuestName, setSavingGuestName] = useState(false);
  const [detailsOpen, setDetailsOpen] = useState(false);
  const [archives, setArchives] = useState<AlbumArchives>({});
  const [slugEditOpen, setSlugEditOpen] = useState(false);
  const [slugDraft, setSlugDraft] = useState("");
  const [slugSaving, setSlugSaving] = useState(false);
  const [pwVisible, setPwVisible] = useState(false);
  const [pwChangeOpen, setPwChangeOpen] = useState(false);
  const [pwNewValue, setPwNewValue] = useState("");
  const [pwSaving, setPwSaving] = useState(false);
  const fileInputRef = useRef<HTMLInputElement>(null);
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
  const [deletingPhoto, setDeletingPhoto] = useState(false);
  // The photo being deleted here and the order it was shown in, to find the one to show next.
  const ownDeleteRef = useRef<{ photoId: string; order: string[] } | null>(null);
  const removedPhotosRef = useRef<Set<string>>(new Set());
  const [queue, setQueue] = useState<UploadItem[]>([]);
  const [refused, setRefused] = useState<RefusedFile[]>([]);
  const [uploadPhase, setUploadPhase] = useState<UploadPhase>("idle");
  const uploadInProgress = uploadPhase !== "idle";
  const [uploadWaitSeconds, setUploadWaitSeconds] = useState(0);
  const [uploadBlock, setUploadBlock] = useState<UploadBlock | null>(null);
  const [showUpDetails, setShowUpDetails] = useState(false);
  const [uploaderName, setUploaderName] = useState("");
  const fileMapRef = useRef<Map<string, File>>(new Map());
  const abortRef = useRef(false);
  const { bytesPerSecond, onSent } = useTransferSpeed(
    uploadPhase === "uploading" && uploadWaitSeconds === 0,
  );
  const uploadGuard = useUploadGuard(uploadPhase === "uploading", abortRef);
  const [selectionMode, setSelectionMode] = useState(false);
  const [tickedIds, setTickedIds] = useState<Set<string>>(new Set());
  const [bulkDeleteOpen, setBulkDeleteOpen] = useState(false);
  const [bulkDeleting, setBulkDeleting] = useState(false);
  const [bulkRenameOpen, setBulkRenameOpen] = useState(false);
  const [bulkRenameName, setBulkRenameName] = useState("");
  const [bulkRenaming, setBulkRenaming] = useState(false);
  const [activePhotographer, setActivePhotographer] = useState<string | null>(null);
  const [showAnonymous, setShowAnonymous] = useState(false);

  // A load that began before a save would otherwise put the old values back on screen.
  const savedFieldsRef = useRef<{
    version: number;
    values: Partial<AlbumDetails & Pick<EventDetail, "guestNameRequired">>;
  }>({ version: 0, values: {} });

  const applySavedFields = (values: (typeof savedFieldsRef.current)["values"]) => {
    const saved = savedFieldsRef.current;
    savedFieldsRef.current = {
      version: saved.version + 1,
      values: { ...saved.values, ...values },
    };
    setEvent((prev) => (prev ? { ...prev, ...values } : prev));
  };

  const fetchEvent = useCallback(() => {
    const startVersion = savedFieldsRef.current.version;
    return fetch(`/api/events/${id}`, { credentials: "include" })
      .then(async (res) => {
        if (res.status === 401) {
          router.push("/auth/login");
          return null;
        }
        if (!res.ok) {
          setLoadFailure(res.status === 404 ? "missing" : "failed");
          return null;
        }
        return (await res.json()) as EventDetail;
      })
      .then((data) => {
        if (data) {
          const saved = savedFieldsRef.current;
          setEvent({
            ...data,
            ...(saved.version > startVersion && saved.values),
            // An answer that was on its way during a deletion still holds the deleted photo.
            photos: data.photos.filter((p) => !removedPhotosRef.current.has(p.id)),
          });
          setQuotaRevision((revision) => revision + 1);
        }
        setLoading(false);
        return data;
      })
      .catch(() => {
        setLoadFailure("failed");
        setLoading(false);
        return null;
      });
  }, [id, router]);

  useEffect(() => {
    fetchEvent();
  }, [fetchEvent]);

  useEffect(() => {
    const controller = new AbortController();
    fetch(`/api/events/${id}/entitlement`, { credentials: "include", signal: controller.signal })
      .then(async (res) => {
        if (res.status === 404) return null;
        if (!res.ok) throw new Error("Entitlement unavailable");
        return (await res.json()) as Entitlement;
      })
      .then((value) => {
        setEntitlement(value);
        setEntitlementError(false);
        setNow(Date.now());
        return value;
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setEntitlement(null);
          setEntitlementError(true);
        }
      });
    return () => controller.abort();
  }, [id, quotaRevision, uploadStatus.pending, uploadStatus.processed, uploadStatus.failed]);

  useEffect(() => {
    if (!event?.id) return;
    const controller = new AbortController();
    fetch(`/api/events/${id}/payment`, { credentials: "include", signal: controller.signal })
      .then(async (res) => {
        if (res.status === 404) return null;
        if (!res.ok) throw new Error("Payment status unavailable");
        return (await res.json()) as PaymentState;
      })
      .then((value) => {
        setPaymentResult({ eventId: id, value, error: false });
        return value;
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setPaymentResult({ eventId: id, value: null, error: true });
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) setRefreshingPayment(false);
      });
    return () => controller.abort();
  }, [event?.id, event?.accessState, id, quotaRevision]);

  const refreshPayment = async () => {
    setRefreshingPayment(true);
    setCheckoutError(false);
    if (!(await fetchEvent())) {
      setPaymentResult({ eventId: id, value: null, error: true });
      setRefreshingPayment(false);
    }
  };

  const findReceipt = async () => {
    setLoadingReceipt(true);
    setReceiptResult(null);
    try {
      const response = await fetch(`/api/events/${id}/receipt`, { credentials: "include" });
      if (!response.ok) throw new Error("Receipt unavailable");
      const result = (await response.json()) as { url: string };
      const link = new URL(result.url);
      if (
        link.protocol !== "https:" ||
        link.host !== "pay.stripe.com" ||
        link.username ||
        link.password ||
        link.hash ||
        !link.pathname.startsWith("/receipts/")
      ) {
        throw new Error("Receipt unavailable");
      }
      setReceiptResult({ eventId: id, url: link.href, error: false });
    } catch {
      setReceiptResult({ eventId: id, url: null, error: true });
    } finally {
      setLoadingReceipt(false);
    }
  };

  const startCheckout = async () => {
    setStartingCheckout(true);
    setCheckoutError(false);
    try {
      const response = await fetch(`/api/events/${id}/checkout`, {
        method: "POST",
        credentials: "include",
      });
      if (!response.ok) throw new Error("Checkout unavailable");
      const result = (await response.json()) as { url: string };
      window.location.assign(result.url);
    } catch {
      setCheckoutError(true);
      setStartingCheckout(false);
    }
  };

  useEffect(() => {
    if (!entitlement?.expiresAt) return;
    const remaining = Date.parse(entitlement.expiresAt) - now;
    if (remaining <= 0) return;
    const timer = window.setTimeout(
      () => {
        setNow(Date.now());
        fetchEvent();
      },
      Math.min(remaining, 2_147_483_647),
    );
    return () => window.clearTimeout(timer);
  }, [entitlement?.expiresAt, now, fetchEvent]);

  const removePhotos = useCallback((ids: string[]) => {
    const removed = removedPhotosRef.current;
    for (const photoId of ids) removed.add(photoId);
    setEvent((prev) =>
      prev ? { ...prev, photos: prev.photos.filter((p) => !removed.has(p.id)) } : prev,
    );
    // The live feed can report the owner's own deletion before the request answers.
    const own = ownDeleteRef.current;
    if (own && removed.has(own.photoId)) {
      const next = photoBeside(own.photoId, own.order, 1, (photoId) => !removed.has(photoId));
      setOpenPhotoId((open) => (open === own.photoId ? (next ?? null) : open));
    }
  }, []);

  const eventLoaded = !!event;
  useEffect(() => {
    if (!eventLoaded || event?.accessState) return;
    // Every live update on this page comes through this one stream. Over plain HTTP a browser opens at
    // most six connections to a site across all tabs, and each open stream holds one.
    const es = new EventSource(`/api/upload/events/${id}/photos/status/stream`, {
      withCredentials: true,
    });
    es.addEventListener("photo-status", (e) => {
      setUploadStatus(JSON.parse(e.data));
    });
    es.addEventListener("download-status", (e) => {
      const archive = JSON.parse(e.data) as AlbumArchive;
      setArchives((prev) => ({ ...prev, [archive.quality]: archive }));
    });
    es.addEventListener("photo-new", (e) => {
      const p = JSON.parse(e.data) as {
        id: string;
        thumbUrl: string;
        displayUrl: string;
        photographerName: string | null;
        placeholderDataUrl: string | null;
        createdAt: string;
        uploadPosition: number;
      };
      setEvent((prev) => {
        if (!prev || prev.photos.some((x) => x.id === p.id)) return prev;
        const photo: Photo = {
          id: p.id,
          photographerName: p.photographerName,
          originalKey: "",
          displayKey: "",
          thumbKey: "",
          thumbUrl: p.thumbUrl,
          displayUrl: p.displayUrl,
          status: "PROCESSED",
          uploadedBy: "ADMIN",
          createdAt: p.createdAt,
          uploadPosition: p.uploadPosition,
          placeholderDataUrl: p.placeholderDataUrl ?? null,
        };
        return { ...prev, photos: [photo, ...prev.photos].sort(byAlbumOrder) };
      });
    });
    es.addEventListener("photo-removed", (e) => {
      removePhotos((JSON.parse(e.data) as { ids: string[] }).ids);
    });
    // EventSource reconnects by itself, but the stream does not replay what it missed.
    let dropped = false;
    es.addEventListener("error", () => {
      dropped = true;
    });
    es.addEventListener("open", () => {
      if (dropped) fetchEvent();
    });
    return () => es.close();
  }, [id, eventLoaded, event?.accessState, fetchEvent, removePhotos]);

  // Backfill safety net: photo-new events can be missed across an SSE reconnect
  // (no replay). Whenever the processed count rises — including the snapshot the
  // stream pushes on (re)connect — refetch the event so the grid catches up.
  const prevProcessed = useRef(0);
  useEffect(() => {
    if (uploadStatus.processed > prevProcessed.current) {
      prevProcessed.current = uploadStatus.processed;
      fetchEvent();
    }
  }, [uploadStatus.processed, fetchEvent]);

  function handleUpload(files: FileList | null) {
    if (uploadInProgress || !files?.length) return;

    const selection = selectFiles(files, fileMapRef.current);
    setRefused(selection.refused);
    setQueue((prev) => [...prev, ...selection.accepted]);
    setShowUpDetails(false);
    void runUploadBatch(selection.accepted);
  }

  async function runUploadBatch(items: UploadItem[]) {
    if (uploadInProgress) return;
    const uploadItems = items
      .map((it) => {
        const file = fileMapRef.current.get(it.id);
        return file ? { uid: it.id, file } : null;
      })
      .filter((x): x is { uid: string; file: File } => x !== null);
    if (uploadItems.length === 0) return;

    const targetIds = new Set(uploadItems.map((it) => it.uid));
    abortRef.current = false;
    setUploadBlock(null);
    setUploadPhase("uploading");
    setQueue((prev) =>
      prev.map((q) => (targetIds.has(q.id) ? { ...q, status: "queued", progress: 0 } : q)),
    );
    try {
      await presignedUpload({
        items: uploadItems,
        initUrl: `/api/upload/events/${id}/photos/init`,
        completeUrl: `/api/upload/events/${id}/photos/complete`,
        photographerName: uploaderName.trim() || undefined,
        shouldAbort: () => abortRef.current,
        onWait: setUploadWaitSeconds,
        onSent,
        onStatus: (uid, status, progress) => {
          setQueue((prev) =>
            prev.map((q) =>
              q.id === uid
                ? {
                    ...q,
                    status,
                    progress:
                      progress ?? (status === "done" || status === "skipped" ? 100 : q.progress),
                  }
                : q,
            ),
          );
        },
      });
    } catch (error) {
      if (error instanceof UploadBlockedError) setUploadBlock(error.reason);
      // Hard failure (e.g. init rejected / insecure context) — mark anything
      // still pending as errored so the user can retry.
      setQueue((prev) =>
        prev.map((q) =>
          targetIds.has(q.id) && (q.status === "queued" || q.status === "uploading")
            ? { ...q, status: "error" as const, progress: 0 }
            : q,
        ),
      );
      // Refreshing the expired session would redirect away from the upload result.
      if (error instanceof UploadBlockedError && error.reason === "session") return;
    } finally {
      if (abortRef.current) setQueue((prev) => markCancelledUploads(prev, targetIds));
      setUploadPhase("idle");
    }

    fetchEvent();
  }

  function handleCancelUpload() {
    abortRef.current = true;
    setUploadPhase("stopping");
  }

  async function handleRetryFailed() {
    setRetryingFailed(true);
    try {
      const res = await fetch(`/api/events/${id}/photos/retry`, {
        method: "POST",
        credentials: "include",
      });
      if (!res.ok) throw new Error("Retry refused");
      const { requeued } = (await res.json()) as { requeued: number };
      // Progress + new thumbnails arrive via the SSE stream.
      if (requeued === 0) {
        toaster.create({ type: "error", title: t("processing.retryImpossible") });
      }
    } catch {
      toaster.create({ type: "error", title: t("processing.retryError") });
    } finally {
      setRetryingFailed(false);
    }
  }

  async function handleRemoveFailed() {
    setRemoveFailedOpen(false);
    setRemovingFailed(true);
    try {
      const res = await fetch(`/api/events/${id}/photos/failed`, {
        method: "DELETE",
        credentials: "include",
      });
      if (!res.ok) throw new Error("Removal refused");
      const { deleted } = (await res.json()) as { deleted: number };
      toaster.create({ type: "success", title: t("processing.removed", { count: deleted }) });
      fetchEvent();
    } catch {
      toaster.create({ type: "error", title: t("processing.removeError") });
    } finally {
      setRemovingFailed(false);
    }
  }

  function handleClearUpload() {
    setUploadBlock(null);
    setQueue([]);
    setRefused([]);
    fileMapRef.current.clear();
  }

  function handleRetryUpload() {
    void runUploadBatch(queue.filter((q) => q.status === "error"));
  }

  function handleContinueUpload() {
    void runUploadBatch(queue.filter((q) => q.status === "cancelled"));
  }

  async function handleDeleteEvent() {
    if (!window.confirm(t("deleteEvent.description"))) return;
    const res = await fetch(`/api/events/${id}`, {
      method: "DELETE",
      credentials: "include",
    });
    if (res.ok) {
      router.replace("/admin");
    } else {
      setError(t("deleteEvent.failed"));
    }
  }

  async function handleDeletePhoto(photoId: string) {
    // The server refuses a second deletion in the same album while one is running.
    if (deletingPhoto) return;
    setDeletingPhoto(true);
    ownDeleteRef.current = { photoId, order: filteredPhotos.map((p) => p.id) };
    try {
      const res = await fetch(`/api/events/${id}/photos/${photoId}`, {
        method: "DELETE",
        credentials: "include",
      });
      // 404: another window deleted it first.
      if (!res.ok && res.status !== 404) throw new Error();
      removePhotos([photoId]);
      toaster.create({ type: "success", title: t("deletePhoto.success") });
      fetchEvent();
    } catch {
      toaster.create({ type: "error", title: t("deletePhoto.failed") });
    } finally {
      ownDeleteRef.current = null;
      setDeletingPhoto(false);
      setDeleteTarget((target) => (target === photoId ? null : target));
    }
  }

  async function copyLink() {
    if (!event) return;
    try {
      await navigator.clipboard.writeText(`${window.location.origin}/gallery/${event.slug}`);
      setCopied(true);
      setTimeout(() => setCopied(false), 1600);
    } catch {
      toaster.create({ type: "error", title: t("copyFailed") });
    }
  }

  async function copyInvite() {
    if (!event) return;
    const link = `${window.location.origin}/gallery/${event.slug}`;
    const text = event.password
      ? t("inviteTemplate", { name: event.name, link, password: event.password })
      : t("inviteTemplateNoPassword", { name: event.name, link });
    try {
      await navigator.clipboard.writeText(text);
      setInviteCopied(true);
      setTimeout(() => setInviteCopied(false), 1600);
    } catch {
      toaster.create({ type: "error", title: t("copyFailed") });
    }
  }

  async function handlePublishAlbum() {
    setPublishing(true);
    try {
      const res = await fetch(`/api/events/${id}`, {
        method: "PATCH",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ status: "READY" }),
      });
      if (!res.ok) {
        toaster.create({
          type: "error",
          title: await albumErrorMessage(res, t("publishFailed"), tFields),
        });
        return;
      }
      const updated = (await res.json()) as Partial<EventDetail>;
      setEvent((prev) => (prev ? { ...prev, status: updated.status ?? "READY" } : prev));
      toaster.create({ type: "success", title: t("published") });
    } catch {
      toaster.create({ type: "error", title: t("publishFailed") });
    } finally {
      setPublishing(false);
    }
  }

  async function saveGuestNameRequirement(required: boolean) {
    setSavingGuestName(true);
    try {
      const res = await fetch(`/api/events/${id}`, {
        method: "PATCH",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ guestNameRequired: required }),
      });
      if (!res.ok) throw new Error(t("guestNameSaveFailed"));
      const updated = (await res.json()) as EventDetail;
      applySavedFields({ guestNameRequired: updated.guestNameRequired });
      toaster.create({ type: "success", title: t("guestNameSaved") });
    } catch {
      toaster.create({ type: "error", title: t("guestNameSaveFailed") });
    } finally {
      setSavingGuestName(false);
    }
  }

  async function handleSaveSlug(e: React.FormEvent) {
    e.preventDefault();
    const cleaned = slugify(slugDraft);
    if (!cleaned) {
      toaster.create({ type: "error", title: tFields("required.slug") });
      return;
    }
    setSlugSaving(true);
    try {
      const res = await fetch(`/api/events/${id}`, {
        method: "PATCH",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ slug: cleaned }),
      });
      if (res.ok) {
        const updated = (await res.json()) as Partial<EventDetail>;
        setEvent((prev) => (prev ? { ...prev, slug: updated.slug ?? cleaned } : prev));
        setSlugEditOpen(false);
        toaster.create({ type: "success", title: t("shareSaved") });
      } else {
        toaster.create({
          type: "error",
          title: await albumErrorMessage(res, t("shareFailed"), tFields),
        });
      }
    } catch {
      toaster.create({ type: "error", title: t("shareFailed") });
    } finally {
      setSlugSaving(false);
    }
  }

  async function handleChangePassword(e: React.FormEvent) {
    e.preventDefault();
    if (!pwNewValue.trim()) return;
    setPwSaving(true);
    try {
      const res = await fetch(`/api/events/${id}/password`, {
        method: "PATCH",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ password: pwNewValue }),
      });
      if (res.ok) {
        toaster.create({ type: "success", title: t("password.saved") });
        setEvent((prev) => (prev ? { ...prev, password: pwNewValue } : prev));
        setPwNewValue("");
        setPwChangeOpen(false);
        setPwVisible(false);
      } else {
        toaster.create({ type: "error", title: t("password.failed") });
      }
    } finally {
      setPwSaving(false);
    }
  }

  const processedPhotos = useMemo(
    () => (event?.photos ?? []).filter((p) => p.status === "PROCESSED"),
    [event],
  );

  const photographers = useMemo(() => {
    const names = new Set<string>();
    for (const p of processedPhotos) {
      if (p.photographerName) names.add(p.photographerName);
    }
    return [...names].sort((a, b) => a.localeCompare(b, undefined, { sensitivity: "base" }));
  }, [processedPhotos]);

  const photographerCounts = useMemo(() => {
    const m = new Map<string, number>();
    for (const p of processedPhotos) {
      if (p.photographerName) m.set(p.photographerName, (m.get(p.photographerName) ?? 0) + 1);
    }
    return m;
  }, [processedPhotos]);

  const anonymousCount = useMemo(
    () => processedPhotos.filter((p) => !p.photographerName).length,
    [processedPhotos],
  );

  const filteredPhotos = useMemo(() => {
    if (showAnonymous) return processedPhotos.filter((p) => !p.photographerName);
    if (activePhotographer)
      return processedPhotos.filter((p) => p.photographerName === activePhotographer);
    return processedPhotos;
  }, [processedPhotos, activePhotographer, showAnonymous]);

  // Ticks outlive a filter change, so bulk actions read this set, never tickedIds: a photo the
  // filter hides must not be deleted or renamed.
  const selectedIds = useMemo(
    () => new Set(filteredPhotos.filter((p) => tickedIds.has(p.id)).map((p) => p.id)),
    [filteredPhotos, tickedIds],
  );

  useEffect(() => {
    if (activePhotographer && !photographers.includes(activePhotographer)) {
      setActivePhotographer(null);
    }
  }, [photographers, activePhotographer]);

  // Photos deleted in another window can empty the selection these dialogs are about.
  useEffect(() => {
    if (selectedIds.size > 0) return;
    setBulkDeleteOpen(false);
    setBulkRenameOpen(false);
  }, [selectedIds]);

  function exitSelection() {
    setSelectionMode(false);
    setTickedIds(new Set());
  }

  function handleToggleSelect(photoId: string) {
    setTickedIds((prev) => {
      const next = new Set(prev);
      if (next.has(photoId)) next.delete(photoId);
      else next.add(photoId);
      return next;
    });
  }

  function handleSelectAll() {
    setTickedIds(new Set(filteredPhotos.map((p) => p.id)));
  }

  async function sendPhotoBatches(method: "DELETE" | "PATCH", ids: string[], change?: object) {
    for (let start = 0; start < ids.length; start += PHOTOS_PER_REQUEST) {
      const res = await fetch(`/api/events/${id}/photos`, {
        method,
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({
          photoIds: ids.slice(start, start + PHOTOS_PER_REQUEST),
          ...change,
        }),
      });
      if (!res.ok) throw new Error(`Photo batch refused with ${res.status}`);
    }
  }

  async function handleBulkDelete() {
    setBulkDeleting(true);
    const ids = [...selectedIds];
    try {
      await sendPhotoBatches("DELETE", ids);
      toaster.create({ type: "success", title: t("bulkDelete.success", { count: ids.length }) });
      exitSelection();
    } catch {
      toaster.create({ type: "error", title: t("bulkDelete.failed") });
    } finally {
      // Earlier batches stay deleted when a later one fails.
      fetchEvent();
      setBulkDeleting(false);
      setBulkDeleteOpen(false);
    }
  }

  async function handleBulkRename(e: React.FormEvent) {
    e.preventDefault();
    setBulkRenaming(true);
    const ids = [...selectedIds];
    const name = bulkRenameName;
    try {
      await sendPhotoBatches("PATCH", ids, { photographerName: name });
      setEvent((prev) =>
        prev
          ? {
              ...prev,
              photos: prev.photos.map((p) =>
                selectedIds.has(p.id) ? { ...p, photographerName: name.trim() || null } : p,
              ),
            }
          : prev,
      );
      toaster.create({ type: "success", title: t("bulkRename.success", { count: ids.length }) });
      setBulkRenameOpen(false);
      setBulkRenameName("");
      exitSelection();
    } catch {
      toaster.create({ type: "error", title: t("bulkRename.failed") });
      fetchEvent();
    } finally {
      setBulkRenaming(false);
    }
  }

  if (loading || (!event && !loadFailure))
    return (
      <Flex minH="100vh" bg="gray.50" align="center" justify="center" color="fgSubtle">
        {tCommon("loading")}
      </Flex>
    );
  if (!event)
    return (
      <Flex
        as="main"
        minH="100vh"
        direction="column"
        align="center"
        justify="center"
        gap="16px"
        px="24px"
        bg="gray.50"
        textAlign="center"
      >
        <Box>
          <Heading as="h1" fontSize="20px" fontWeight="600">
            {loadFailure === "missing"
              ? t("unavailable.missingTitle")
              : t("unavailable.failedTitle")}
          </Heading>
          {loadFailure === "missing" && (
            <Text fontSize="14px" color="fgMuted" mt="6px">
              {t("unavailable.missingBody")}
            </Text>
          )}
        </Box>
        <Flex gap="9px" wrap="wrap" justify="center">
          <Button
            variant={loadFailure === "missing" ? "solid" : "outline"}
            colorPalette={loadFailure === "missing" ? "accent" : undefined}
            borderRadius="control"
            onClick={() => router.push("/admin")}
          >
            {t("backToEvents")}
          </Button>
          {loadFailure === "failed" && (
            <Button
              colorPalette="accent"
              borderRadius="control"
              onClick={() => {
                setLoading(true);
                void fetchEvent();
              }}
            >
              {tCommon("tryAgain")}
            </Button>
          )}
        </Flex>
      </Flex>
    );

  const expired =
    event.accessState === "expired" ||
    (!!entitlement?.expiresAt && Date.parse(entitlement.expiresAt) <= now);
  const pending = event.accessState === "pending";
  const inactive = expired || pending;
  // Photos still being sent are in no count, and the status stream trails a finished upload, so a
  // photo it has not counted yet is still on its way.
  const awaitingPhotos =
    uploadInProgress ||
    uploadStatus.pending > 0 ||
    (uploadStatus.total < event.photos.length &&
      event.photos.some((p) => p.status === "PENDING" || p.status === "PROCESSING"));
  const quotaFull = !!entitlement && entitlement.usedOriginalBytes >= entitlement.originalBytes;
  const paymentHold = !!entitlement?.paymentHold;
  const uploadUnavailable = paymentHold || quotaFull || !!entitlement?.uploadBlocked;
  const paymentStatus =
    payment?.reviewRequired && payment.status !== "refunded" && payment.status !== "disputed"
      ? "review"
      : payment?.status;
  const paymentLabel =
    paymentStatus === "failed" ||
    paymentStatus === "cancelled" ||
    paymentStatus === "refunded" ||
    paymentStatus === "disputed" ||
    paymentStatus === "review"
      ? t(`payment.${paymentStatus}`)
      : t("quota.pending");
  const paymentDescription = paymentError
    ? t("payment.unavailable")
    : paymentStatus === "failed" ||
        paymentStatus === "cancelled" ||
        paymentStatus === "refunded" ||
        paymentStatus === "disputed" ||
        paymentStatus === "review"
      ? t(`payment.${paymentStatus}Description`)
      : t("quota.pendingDescription");
  const statusLabel = expired
    ? t("quota.expired")
    : paymentHold
      ? paymentLabel
      : pending
        ? paymentLabel
        : event.status === "DRAFT"
          ? t("status.draft")
          : event.status === "READY"
            ? t("status.ready")
            : t("status.processing");
  const expiryLabel = entitlement?.expiresAt
    ? new Intl.DateTimeFormat(undefined, {
        year: "numeric",
        month: "short",
        day: "numeric",
        hour: "2-digit",
        minute: "2-digit",
        second: "2-digit",
        timeZoneName: "short",
      }).format(new Date(entitlement.expiresAt))
    : null;
  const hasPending = uploadStatus.pending > 0;
  const shareLink = `${typeof window !== "undefined" ? window.location.origin : ""}/gallery/${event.slug}`;

  const deletePhotoConfirmation = (
    <AlertDialog
      open={deleteTarget !== null}
      title={t("deletePhoto.title")}
      description={t("deletePhoto.description")}
      cancelLabel={tCommon("cancel")}
      confirmLabel={deletingPhoto ? "…" : t("deletePhoto.deleteButton")}
      destructive
      onCancel={() => setDeleteTarget(null)}
      onConfirm={() => {
        if (deleteTarget) handleDeletePhoto(deleteTarget);
      }}
    />
  );

  const gridPhotos = filteredPhotos.map((p) => ({
    id: p.id,
    thumbUrl: p.thumbUrl,
    displayUrl: p.displayUrl,
    photographerName: p.photographerName,
    status: p.status,
    placeholderDataUrl: p.placeholderDataUrl,
    onOpen: () => {},
  }));

  const total = uploadStatus.pending + uploadStatus.processed;
  const progressPct = total ? Math.round((uploadStatus.processed / total) * 100) : 0;

  const eventDate = new Date(event.createdAt).toLocaleDateString(undefined, {
    month: "short",
    day: "numeric",
    year: "numeric",
  });

  const receipt = receiptResult?.eventId === id ? receiptResult : null;
  const paymentActions = (pending || payment?.receiptAvailable || payment?.supportEmail) && (
    <Box mb="16px">
      <Flex gap="10px" align="center" wrap="wrap">
        {pending && (
          <Button
            variant="outline"
            borderRadius="control"
            loading={refreshingPayment}
            onClick={refreshPayment}
          >
            {t("payment.refresh")}
          </Button>
        )}
        {payment?.receiptAvailable && (
          <Button
            variant="outline"
            borderRadius="control"
            loading={loadingReceipt}
            onClick={findReceipt}
          >
            {t("payment.findReceipt")}
          </Button>
        )}
        {payment?.supportEmail && (
          <Button asChild variant="outline" borderRadius="control">
            <a
              href={`mailto:${encodeURIComponent(payment.supportEmail).replace("%40", "@")}?subject=Pixshar%20album`}
            >
              {t("payment.contactSupport")}
            </a>
          </Button>
        )}
      </Flex>
      {receipt?.url && (
        <Link
          href={receipt.url}
          target="_blank"
          rel="noopener noreferrer"
          mt="10px"
          display="inline-block"
        >
          {t("payment.openReceipt")}
        </Link>
      )}
      {receipt?.error && (
        <Text role="alert" fontSize="13px" color="danger" mt="10px">
          {t("payment.receiptUnavailable")}
        </Text>
      )}
    </Box>
  );

  const quotaSummary = (
    <>
      {entitlement && (
        <Card.Root mb="16px" bg="surface" borderColor="border" borderRadius="card">
          <Card.Body px="16px" py="15px">
            <Progress.Root
              value={Math.min(
                100,
                (entitlement.usedOriginalBytes / entitlement.originalBytes) * 100,
              )}
              colorPalette={quotaFull ? "orange" : "accent"}
            >
              <Flex justify="space-between" align="baseline" gap="12px" wrap="wrap" mb="8px">
                <Progress.Label fontSize="13px" fontWeight="500">
                  {t("quota.usage")}
                </Progress.Label>
                <Text fontSize="13px" color="fgMuted">
                  {t("quota.used", {
                    used: formatBytes(entitlement.usedOriginalBytes),
                    total: formatBytes(entitlement.originalBytes),
                  })}
                </Text>
              </Flex>
              <Progress.Track>
                <Progress.Range />
              </Progress.Track>
            </Progress.Root>
            {expiryLabel && (
              <Text fontSize="13px" color="fgMuted" mt="10px">
                {t("quota.endsAt", { date: expiryLabel })}
              </Text>
            )}
          </Card.Body>
        </Card.Root>
      )}
      {entitlementError && (
        <Alert.Root status="warning" mb="16px" borderRadius="card">
          <Alert.Indicator />
          <Alert.Description>{t("quota.unavailable")}</Alert.Description>
        </Alert.Root>
      )}
    </>
  );

  if (inactive) {
    return (
      <Box minH="100vh" bg="gray.50">
        <Box maxW="920px" mx="auto" px={{ base: "16px", sm: "28px" }} pt="30px" pb="48px">
          <Button
            onClick={() => router.push("/admin")}
            variant="plain"
            p="0"
            mb="20px"
            color="fgMuted"
          >
            {t("backToEvents")}
          </Button>
          <Flex justify="space-between" align="flex-start" gap="16px" wrap="wrap" mb="22px">
            <Box>
              <Flex align="center" gap="11px" wrap="wrap">
                <Heading as="h1" fontSize="26px" fontWeight="600" m="0">
                  {event.name}
                </Heading>
                <Badge colorPalette="gray" variant="subtle" borderRadius="pill">
                  {statusLabel}
                </Badge>
              </Flex>
              <Text fontSize="14px" color="fgMuted" mt="7px">
                {tEvents("eventDate", { date: eventDate })}
              </Text>
            </Box>
            <Button
              onClick={handleDeleteEvent}
              variant="outline"
              borderColor="red.200"
              color="danger"
              borderRadius="control"
            >
              {tCommon("delete")}
            </Button>
          </Flex>
          {quotaSummary}
          <Alert.Root
            status={
              expired ||
              paymentError ||
              paymentStatus === "failed" ||
              paymentStatus === "cancelled" ||
              paymentStatus === "refunded" ||
              paymentStatus === "disputed" ||
              paymentStatus === "review"
                ? "warning"
                : "info"
            }
            mb="16px"
            borderRadius="card"
          >
            <Alert.Indicator />
            <Alert.Description>
              {expired ? t("quota.expiredDescription") : paymentDescription}
            </Alert.Description>
          </Alert.Root>
          {paymentActions}
          {pending &&
            testCheckout &&
            paymentResult?.eventId === id &&
            !paymentResult.error &&
            !payment && (
              <PurchaseOffer
                eventId={id}
                onChanged={() => setQuotaRevision((revision) => revision + 1)}
              />
            )}
          {checkoutError && (
            <Alert.Root status="error" mb="16px" borderRadius="card">
              <Alert.Indicator />
              <Alert.Description>{t("payment.checkoutError")}</Alert.Description>
            </Alert.Root>
          )}
          {pending && payment?.checkoutAvailable && (
            <Button onClick={startCheckout} loading={startingCheckout} colorPalette="accent">
              {t("payment.continueCheckout")}
            </Button>
          )}
          {error && (
            <Text fontSize="13px" color="danger" mt="12px">
              {error}
            </Text>
          )}
        </Box>
      </Box>
    );
  }

  return (
    <>
      <Box
        className="pixshar-print-hide"
        minH="100vh"
        bg="gray.50"
        animation="pxFade .35s ease both"
      >
        <Box maxW="920px" mx="auto" px={{ base: "16px", sm: "28px" }} pt="30px" pb="48px">
          <Button
            onClick={() => router.push("/admin")}
            variant="plain"
            h="auto"
            p="0"
            mb="20px"
            gap="6px"
            fontSize="13.5px"
            fontWeight="400"
            color="fgMuted"
            transition="color .15s"
            _hover={{ color: "fg" }}
          >
            <svg
              width="15"
              height="15"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2"
            >
              <path d="m15 18-6-6 6-6"></path>
            </svg>
            {t("backToEvents")}
          </Button>

          <Flex justify="space-between" align="flex-start" gap="16px" wrap="wrap" mb="22px">
            <Box>
              <Flex align="center" gap="11px" wrap="wrap">
                <Heading as="h1" fontSize="26px" fontWeight="600" letterSpacing="-.025em" m="0">
                  {event.name}
                </Heading>
                <Badge
                  colorPalette={
                    paymentHold ? "orange" : (EVENT_STATUS_PALETTE[event.status] ?? "gray")
                  }
                  variant="subtle"
                  h="24px"
                  px="10px"
                  gap="5px"
                  borderRadius="pill"
                  fontSize="11.5px"
                  fontWeight="500"
                >
                  <Box w="6px" h="6px" borderRadius="50%" bg="colorPalette.solid" />
                  {statusLabel}
                </Badge>
              </Flex>
              <Flex align="center" columnGap="14px" mt="4px" wrap="wrap">
                <Text fontSize="14px" color="fgMuted">
                  {tEvents("eventDate", { date: eventDate })}
                </Text>
                <Button
                  onClick={() => setDetailsOpen(true)}
                  variant="plain"
                  h="28px"
                  p="0"
                  gap="5px"
                  color="accent"
                  fontSize="13.5px"
                  fontWeight="500"
                  _hover={{ textDecoration: "underline" }}
                >
                  <svg
                    width="15"
                    height="15"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                  >
                    <path d="M12 20h9M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z"></path>
                  </svg>
                  {t("details.edit")}
                </Button>
              </Flex>
            </Box>
            <Flex gap="9px" wrap="wrap">
              <DownloadButton
                slug={event.slug}
                eventId={event.id}
                photoCount={processedPhotos.length}
                archive={archives.DISPLAY}
                emptyState={
                  awaitingPhotos ? "processing" : uploadStatus.failed > 0 ? "no-downloads" : "empty"
                }
              />
              <Button
                onClick={() =>
                  window.open(`/admin/events/${event.id}/preview`, `preview-${event.id}`)?.focus()
                }
                variant="outline"
                h="38px"
                px="14px"
                gap="6px"
                borderRadius="control"
                borderColor="border"
                bg="surface"
                color="fg"
                fontSize="13.5px"
                fontWeight="500"
                transition="background .15s"
                _hover={{ bg: "bg" }}
              >
                <svg
                  width="15"
                  height="15"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z"></path>
                  <circle cx="12" cy="12" r="3"></circle>
                </svg>
                {t("preview")}
              </Button>
              <Button
                onClick={handleDeleteEvent}
                variant="outline"
                h="38px"
                px="14px"
                gap="6px"
                borderRadius="control"
                borderColor="red.200"
                bg="surface"
                color="danger"
                fontSize="13.5px"
                fontWeight="500"
                transition="background .15s"
                _hover={{ bg: "red.50" }}
              >
                <svg
                  width="15"
                  height="15"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <path d="M3 6h18M8 6V4a2 2 0 0 1 2-2h4a2 2 0 0 1 2 2v2m3 0v14a2 2 0 0 1-2 2H7a2 2 0 0 1-2-2V6"></path>
                </svg>
                {tCommon("delete")}
              </Button>
            </Flex>
          </Flex>

          {quotaSummary}
          {paymentHold && (
            <Alert.Root status="warning" mb="16px" borderRadius="card">
              <Alert.Indicator />
              <Alert.Description>{t("quota.paymentHold")}</Alert.Description>
            </Alert.Root>
          )}

          {paymentActions}

          {event.status === "DRAFT" && (
            <Alert.Root status="info" mb="16px" borderRadius="card">
              <Alert.Indicator />
              <Flex flex="1" align="center" justify="space-between" gap="12px" wrap="wrap">
                <Alert.Description fontSize="13.5px">{t("draftBanner")}</Alert.Description>
                <Button
                  size="sm"
                  colorPalette="accent"
                  borderRadius="control"
                  disabled={publishing}
                  onClick={handlePublishAlbum}
                >
                  {publishing ? t("publishing") : t("publishAlbum")}
                </Button>
              </Flex>
            </Alert.Root>
          )}

          {/* Share link */}
          <Card.Root
            mb="16px"
            bg="surface"
            borderWidth="1px"
            borderColor="border"
            borderRadius="card"
          >
            <Card.Body px="16px" py="15px">
              <Flex
                align="center"
                gap="6px"
                mb="8px"
                fontSize="12.5px"
                fontWeight="500"
                color="gray.600"
              >
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <path d="M10 13a5 5 0 0 0 7 0l3-3a5 5 0 0 0-7-7l-1 1"></path>
                  <path d="M14 11a5 5 0 0 0-7 0l-3 3a5 5 0 0 0 7 7l1-1"></path>
                </svg>
                {t("shareGallery")}
              </Flex>
              <Flex
                w="100%"
                minW="0"
                minH="38px"
                align="center"
                px="12px"
                py="8px"
                mb="10px"
                bg="bg"
                borderRadius="control"
                fontSize="13px"
                fontFamily="mono"
                color="gray.700"
                wordBreak="break-all"
                whiteSpace="normal"
              >
                {shareLink}
              </Flex>
              <Flex gap="9px" align="center" wrap="wrap">
                <Button
                  onClick={() => void copyLink()}
                  variant="outline"
                  h="38px"
                  px="14px"
                  gap="6px"
                  borderRadius="control"
                  borderColor="border"
                  bg={copied ? "green.50" : "surface"}
                  color={copied ? "success" : "fg"}
                  fontSize="13.5px"
                  fontWeight="500"
                  transition="all .15s"
                >
                  {copied ? t("copied") : t("copyLink")}
                </Button>
                <Button
                  onClick={() => void copyInvite()}
                  variant="outline"
                  h="38px"
                  px="14px"
                  gap="6px"
                  borderRadius="control"
                  borderColor="border"
                  bg={inviteCopied ? "green.50" : "surface"}
                  color={inviteCopied ? "success" : "fg"}
                  fontSize="13.5px"
                  fontWeight="500"
                  transition="all .15s"
                >
                  {inviteCopied ? t("inviteCopied") : t("copyInvite")}
                </Button>
                <Button
                  onClick={() => {
                    setQrLoaded(false);
                    setQrOpen(true);
                  }}
                  variant="outline"
                  h="38px"
                  px="14px"
                  gap="6px"
                  borderRadius="control"
                  borderColor="border"
                  bg="surface"
                  color="fg"
                  fontSize="13.5px"
                  fontWeight="500"
                  _hover={{ bg: "bg" }}
                >
                  {t("printableQr")}
                </Button>
                <Button
                  onClick={() => {
                    setSlugEditOpen((o) => !o);
                    setSlugDraft(event.slug);
                  }}
                  variant="outline"
                  h="38px"
                  px="12px"
                  borderRadius="control"
                  borderColor="border"
                  bg="surface"
                  color="fgMuted"
                  fontSize="13px"
                  fontWeight="400"
                  _hover={{ bg: "bg", color: "fg" }}
                >
                  {t("editShare")}
                </Button>
              </Flex>
              {slugEditOpen && (
                <chakra.form onSubmit={handleSaveSlug} mt="12px">
                  <Alert.Root status="warning" mb="12px" borderRadius="control">
                    <Alert.Indicator />
                    <Alert.Description fontSize="13px">{t("editShareWarning")}</Alert.Description>
                  </Alert.Root>
                  <Field.Root>
                    <Field.Label fontSize="12.5px" fontWeight="500" color="fgMuted" mb="6px">
                      {t("editShareLabel")}
                    </Field.Label>
                    <Flex gap="8px" align="center" wrap="wrap" w="100%">
                      <Input
                        value={slugDraft}
                        onChange={(e) => setSlugDraft(e.target.value)}
                        placeholder="slug"
                        required
                        flex="1"
                        minW="160px"
                        h="38px"
                        borderRadius="control"
                        fontSize="13px"
                        fontFamily="mono"
                      />
                      <Button
                        type="submit"
                        disabled={slugSaving || !slugDraft.trim()}
                        h="38px"
                        px="14px"
                        borderRadius="control"
                        colorPalette="accent"
                        fontSize="13px"
                      >
                        {slugSaving ? t("savingShare") : t("saveShare")}
                      </Button>
                    </Flex>
                  </Field.Root>
                </chakra.form>
              )}
            </Card.Body>
          </Card.Root>

          {/* Password */}
          <Card.Root
            mb="16px"
            bg="surface"
            borderWidth="1px"
            borderColor="border"
            borderRadius="card"
          >
            <Card.Body px="16px" py="15px">
              <Flex
                align="center"
                gap="6px"
                mb="8px"
                fontSize="12.5px"
                fontWeight="500"
                color="gray.600"
              >
                <svg
                  width="14"
                  height="14"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2"
                >
                  <rect x="3" y="11" width="18" height="11" rx="2" ry="2"></rect>
                  <path d="M7 11V7a5 5 0 0 1 10 0v4"></path>
                </svg>
                {t("password.label")}
              </Flex>
              <Flex gap="9px" align="center" wrap="wrap" mb={pwChangeOpen ? "12px" : "0"}>
                <Flex
                  flex="1"
                  minW="160px"
                  h="38px"
                  align="center"
                  px="12px"
                  bg="bg"
                  borderRadius="control"
                  fontSize="13px"
                  fontFamily="mono"
                  color="gray.700"
                  overflow="hidden"
                  whiteSpace="nowrap"
                  textOverflow="ellipsis"
                  letterSpacing={pwVisible ? undefined : "0.12em"}
                >
                  {event.password == null ? (
                    <Text as="span" color="fgSubtle" fontFamily="inherit" letterSpacing="normal">
                      {t("password.notAvailable")}
                    </Text>
                  ) : pwVisible ? (
                    event.password
                  ) : (
                    "•".repeat(Math.max(event.password.length, 8))
                  )}
                </Flex>
                {event.password != null && (
                  <Button
                    onClick={() => setPwVisible((v) => !v)}
                    title={pwVisible ? t("password.hide") : t("password.show")}
                    variant="outline"
                    h="38px"
                    px="12px"
                    gap="5px"
                    borderRadius="control"
                    borderColor="border"
                    bg="surface"
                    color="gray.600"
                    fontSize="13px"
                    fontWeight="400"
                    _hover={{ bg: "bg" }}
                  >
                    {pwVisible ? (
                      <svg
                        width="15"
                        height="15"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                      >
                        <path d="M17.94 17.94A10.07 10.07 0 0 1 12 20c-7 0-11-8-11-8a18.45 18.45 0 0 1 5.06-5.94"></path>
                        <path d="M9.9 4.24A9.12 9.12 0 0 1 12 4c7 0 11 8 11 8a18.5 18.5 0 0 1-2.16 3.19"></path>
                        <line x1="1" y1="1" x2="23" y2="23"></line>
                      </svg>
                    ) : (
                      <svg
                        width="15"
                        height="15"
                        viewBox="0 0 24 24"
                        fill="none"
                        stroke="currentColor"
                        strokeWidth="2"
                      >
                        <path d="M2 12s3.5-7 10-7 10 7 10 7-3.5 7-10 7-10-7-10-7Z"></path>
                        <circle cx="12" cy="12" r="3"></circle>
                      </svg>
                    )}
                    {pwVisible ? t("password.hide") : t("password.show")}
                  </Button>
                )}
                <Button
                  onClick={() => {
                    setPwChangeOpen((o) => !o);
                    setPwNewValue("");
                  }}
                  variant="outline"
                  h="38px"
                  px="12px"
                  gap="5px"
                  borderRadius="control"
                  borderColor="border"
                  bg="surface"
                  color="fg"
                  fontSize="13px"
                  fontWeight="500"
                  _hover={{ bg: "bg" }}
                >
                  {t("password.change")}
                </Button>
              </Flex>
              {pwChangeOpen && (
                <chakra.form
                  onSubmit={handleChangePassword}
                  display="flex"
                  gap="8px"
                  alignItems="center"
                  flexWrap="wrap"
                  pt="4px"
                >
                  <Input
                    type="password"
                    value={pwNewValue}
                    onChange={(e) => setPwNewValue(e.target.value)}
                    placeholder={t("password.newPassword")}
                    required
                    autoFocus
                    flex="1"
                    minW="180px"
                    h="38px"
                    borderRadius="control"
                    fontSize="13px"
                  />
                  <Button
                    type="submit"
                    disabled={pwSaving || !pwNewValue.trim()}
                    h="38px"
                    px="16px"
                    borderRadius="control"
                    bg="fg"
                    color="surface"
                    fontSize="13px"
                    fontWeight="500"
                    _hover={{ bg: "gray.800" }}
                  >
                    {pwSaving ? t("password.saving") : t("password.save")}
                  </Button>
                  <Button
                    type="button"
                    onClick={() => setPwChangeOpen(false)}
                    variant="outline"
                    h="38px"
                    px="12px"
                    borderRadius="control"
                    borderColor="border"
                    bg="surface"
                    color="gray.600"
                    fontSize="13px"
                    fontWeight="400"
                    _hover={{ bg: "bg" }}
                  >
                    {tCommon("cancel")}
                  </Button>
                </chakra.form>
              )}
            </Card.Body>
          </Card.Root>

          <Card.Root mb="16px" borderColor="border" borderRadius="card">
            <Card.Body>
              <Checkbox.Root
                checked={event.guestNameRequired}
                disabled={savingGuestName}
                onCheckedChange={({ checked }) => void saveGuestNameRequirement(checked === true)}
              >
                <Checkbox.HiddenInput />
                <Checkbox.Control />
                <Checkbox.Label>{t("guestNameRequired")}</Checkbox.Label>
              </Checkbox.Root>
              <Text fontSize="sm" color="fgMuted" mt="2">
                {t("guestNameHelp")}
              </Text>
            </Card.Body>
          </Card.Root>

          {/* Processing */}
          {hasPending && (
            <Alert.Root
              colorPalette="orange"
              variant="subtle"
              borderWidth="1px"
              borderColor="colorPalette.200"
              borderRadius="card"
              px="16px"
              py="15px"
              mb="16px"
              alignItems="stretch"
              flexDirection="column"
              gap="11px"
            >
              <Flex align="center" gap="10px">
                <chakra.svg
                  width="17px"
                  height="17px"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2.4"
                  strokeLinecap="round"
                  color="colorPalette.solid"
                  animation="pxSpin 1s linear infinite"
                >
                  <path d="M21 12a9 9 0 1 1-6.2-8.5"></path>
                </chakra.svg>
                <Alert.Title fontSize="13.5px" fontWeight="500" color="colorPalette.700">
                  {t("processing.banner", { processed: uploadStatus.processed, total })}
                </Alert.Title>
              </Flex>
              <Progress.Root value={progressPct} colorPalette="orange">
                <Progress.Track h="7px" borderRadius="pill" bg="colorPalette.200">
                  <Progress.Range borderRadius="pill" transition="width .6s ease" />
                </Progress.Track>
              </Progress.Root>
            </Alert.Root>
          )}

          {/* Failed processing */}
          {uploadStatus.failed > 0 && (
            <Alert.Root
              colorPalette="red"
              variant="subtle"
              borderWidth="1px"
              borderColor="colorPalette.200"
              borderRadius="card"
              px="16px"
              py="13px"
              mb="16px"
              gap="12px"
              flexWrap="wrap"
              justifyContent="space-between"
              alignItems="center"
            >
              <Alert.Title fontSize="13.5px" fontWeight="500" color="colorPalette.700">
                {t("processing.failed", { count: uploadStatus.failed })}
              </Alert.Title>
              <Flex gap="8px">
                {uploadStatus.canRetryFailed && !paymentHold && !entitlement?.uploadBlocked && (
                  <Button
                    onClick={handleRetryFailed}
                    disabled={retryingFailed || removingFailed}
                    variant="outline"
                    h="32px"
                    px="13px"
                    borderRadius="control"
                    borderColor="colorPalette.200"
                    bg="surface"
                    color="danger"
                    fontSize="12.5px"
                    fontWeight="500"
                  >
                    {retryingFailed ? t("processing.retrying") : t("processing.retryFailed")}
                  </Button>
                )}
                <Button
                  onClick={() => setRemoveFailedOpen(true)}
                  disabled={retryingFailed || removingFailed}
                  variant="outline"
                  h="32px"
                  px="13px"
                  borderRadius="control"
                  borderColor="colorPalette.200"
                  bg="surface"
                  color="danger"
                  fontSize="12.5px"
                  fontWeight="500"
                >
                  {removingFailed ? t("processing.removing") : t("processing.remove")}
                </Button>
              </Flex>
            </Alert.Root>
          )}

          {uploadUnavailable && !paymentHold && (
            <Alert.Root status="warning" mb="16px" borderRadius="card">
              <Alert.Indicator />
              <Alert.Description>
                {quotaFull ? t("quota.full") : t("quota.reconciling")}
              </Alert.Description>
            </Alert.Root>
          )}
          {/* Photographer name (optional) */}
          <Field.Root mb="10px" hidden={uploadUnavailable}>
            <Field.Label fontSize="13px" fontWeight="500" color="gray.600" mb="6px">
              {t("upload.photographerNameLabel")}
            </Field.Label>
            <Input
              value={uploaderName}
              onChange={(e) => setUploaderName(e.target.value)}
              placeholder={t("upload.photographerNamePlaceholder")}
              h="38px"
              borderRadius="control"
              fontSize="14px"
              bg="surface"
            />
          </Field.Root>

          {/* Upload zone */}
          <Box
            hidden={uploadUnavailable}
            onClick={() => fileInputRef.current?.click()}
            onDragOver={(event) => {
              event.preventDefault();
              event.dataTransfer.dropEffect = uploadUnavailable ? "none" : "copy";
            }}
            onDrop={(event) => {
              event.preventDefault();
              if (!uploadUnavailable) handleUpload(event.dataTransfer.files);
            }}
            borderWidth="1.5px"
            borderStyle="dashed"
            borderColor="gray.300"
            borderRadius="card"
            bg="surface"
            px="20px"
            py="30px"
            mb="16px"
            textAlign="center"
            cursor={uploadInProgress ? "default" : "pointer"}
            transition="border-color .15s, background .15s"
            _hover={uploadInProgress ? undefined : { borderColor: "accent", bg: "accent.subtle" }}
          >
            <chakra.input
              type="file"
              disabled={uploadUnavailable || uploadInProgress}
              accept="image/*"
              multiple
              ref={fileInputRef}
              onChange={(e) => {
                handleUpload(e.currentTarget.files);
                e.currentTarget.value = "";
              }}
              display="none"
            />
            <Flex
              w="42px"
              h="42px"
              borderRadius="11px"
              bg="accent.subtle"
              color="accent"
              align="center"
              justify="center"
              mx="auto"
              mb="12px"
            >
              <svg
                width="20"
                height="20"
                viewBox="0 0 24 24"
                fill="none"
                stroke="currentColor"
                strokeWidth="2"
                strokeLinecap="round"
                strokeLinejoin="round"
              >
                <path d="M12 17V3m0 0L7 8m5-5 5 5"></path>
                <path d="M5 17v2a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-2"></path>
              </svg>
            </Flex>
            <Text fontSize="14.5px" fontWeight="500" mb="3px">
              {t("upload.dropzoneMain")}{" "}
              <Text as="span" color="accent">
                {t("upload.browse")}
              </Text>
            </Text>
            <Text fontSize="12.5px" color="fgSubtle">
              {t("upload.hint")}
            </Text>
          </Box>

          <RefusedFiles files={refused} />

          {uploadBlock && !uploadUnavailable && (
            <Alert.Root status="warning" mb="12px" borderRadius="card">
              <Alert.Indicator />
              <Alert.Description>
                {uploadBlock === "payment" ? t("quota.paymentHold") : tUploadBlock(uploadBlock)}
              </Alert.Description>
            </Alert.Root>
          )}

          {/* Upload tray */}
          {queue.length > 0 && (
            <UploadTray
              queue={queue}
              phase={uploadPhase}
              waitSeconds={uploadWaitSeconds}
              bytesPerSecond={bytesPerSecond}
              showDetails={showUpDetails}
              onToggleDetails={() => setShowUpDetails((s) => !s)}
              onClear={handleClearUpload}
              onCancel={handleCancelUpload}
              onRetry={handleRetryUpload}
              onContinue={handleContinueUpload}
              size="large"
            />
          )}

          {/* Download archive */}
          <Flex align="center" justify="space-between" m="6px 0 14px">
            <Heading as="h2" fontSize="16px" fontWeight="600" m="0">
              {t("downloadArchive")}
            </Heading>
          </Flex>
          <DownloadPanel eventId={event.id} archives={archives} />

          {/* Photos header + bulk-select toolbar */}
          <Flex align="center" justify="space-between" gap="10px" wrap="wrap" m="6px 0 14px">
            <Heading as="h2" fontSize="16px" fontWeight="600" m="0">
              {t("photos")}
            </Heading>

            {selectionMode ? (
              <Flex align="center" gap="7px" wrap="wrap">
                {/* Selected count */}
                <Text fontSize="13px" color="gray.600" fontWeight="500" minW="90px">
                  {selectedIds.size > 0
                    ? t("bulkSelect.selected", { count: selectedIds.size })
                    : t("bulkSelect.noneSelected")}
                </Text>

                {/* Select all / Deselect all */}
                <Button
                  onClick={
                    selectedIds.size === filteredPhotos.length
                      ? () => setTickedIds(new Set())
                      : handleSelectAll
                  }
                  variant="outline"
                  h="32px"
                  px="11px"
                  borderRadius="7px"
                  borderColor="border"
                  bg="surface"
                  color="fg"
                  fontSize="12.5px"
                  fontWeight="500"
                  _hover={{ bg: "bg" }}
                >
                  {selectedIds.size === filteredPhotos.length
                    ? t("bulkSelect.deselectAll")
                    : t("bulkSelect.selectAll")}
                </Button>

                {/* Set photographer */}
                <Button
                  onClick={() => {
                    setBulkRenameName("");
                    setBulkRenameOpen(true);
                  }}
                  disabled={selectedIds.size === 0}
                  variant="outline"
                  h="32px"
                  px="11px"
                  borderRadius="7px"
                  borderColor="border"
                  bg="surface"
                  color="fg"
                  fontSize="12.5px"
                  fontWeight="500"
                  _hover={{ bg: "bg" }}
                  _disabled={{ bg: "bg", color: "fgSubtle", cursor: "not-allowed" }}
                >
                  {t("bulkRename.button")}
                </Button>

                {/* Delete selected */}
                <Button
                  onClick={() => setBulkDeleteOpen(true)}
                  disabled={selectedIds.size === 0}
                  variant="outline"
                  h="32px"
                  px="11px"
                  borderRadius="7px"
                  borderColor="red.200"
                  bg="surface"
                  color="danger"
                  fontSize="12.5px"
                  fontWeight="500"
                  _hover={{ bg: "red.50" }}
                  _disabled={{ borderColor: "border", color: "fgSubtle", cursor: "not-allowed" }}
                >
                  {t("bulkDelete.button")}
                  {selectedIds.size > 0 ? ` (${selectedIds.size})` : ""}
                </Button>

                {/* Cancel */}
                <Button
                  onClick={exitSelection}
                  variant="outline"
                  h="32px"
                  px="11px"
                  borderRadius="7px"
                  borderColor="border"
                  bg="bg"
                  color="gray.600"
                  fontSize="12.5px"
                  fontWeight="500"
                  _hover={{ bg: "border" }}
                >
                  {t("bulkSelect.cancel")}
                </Button>
              </Flex>
            ) : (
              <Flex align="center" gap="10px">
                <Text fontSize="13px" color="fgMuted">
                  {t("totalPhotos", { count: event.photos.length })}
                </Text>
                {event.photos.some((p) => p.status === "PROCESSED") && (
                  <Button
                    onClick={() => setSelectionMode(true)}
                    variant="outline"
                    h="30px"
                    px="11px"
                    borderRadius="7px"
                    borderColor="border"
                    bg="surface"
                    color="gray.600"
                    fontSize="12.5px"
                    fontWeight="500"
                    _hover={{ bg: "bg" }}
                  >
                    {t("bulkSelect.select")}
                  </Button>
                )}
              </Flex>
            )}
          </Flex>

          {/* Photographer filter chips */}
          {(photographers.length > 0 || anonymousCount > 0) && (
            <Flex gap="6px" wrap="wrap" mb="14px">
              {/* All */}
              <FilterChip
                active={!activePhotographer && !showAnonymous}
                onClick={() => {
                  setActivePhotographer(null);
                  setShowAnonymous(false);
                }}
              >
                {t("photoFilter.all")}
                <FilterChipCount>{processedPhotos.length}</FilterChipCount>
              </FilterChip>

              {/* Named photographers */}
              {photographers.map((name) => {
                const active = activePhotographer === name && !showAnonymous;
                return (
                  <FilterChip
                    key={name}
                    active={active}
                    onClick={() => {
                      setShowAnonymous(false);
                      setActivePhotographer(active ? null : name);
                    }}
                  >
                    {name}
                    <FilterChipCount>{photographerCounts.get(name)}</FilterChipCount>
                  </FilterChip>
                );
              })}

              {/* Anonymous (no name set) — admin only */}
              {anonymousCount > 0 && (
                <FilterChip
                  active={showAnonymous}
                  bg={showAnonymous ? "fgMuted" : undefined}
                  borderColor={showAnonymous ? "fgMuted" : undefined}
                  color={showAnonymous ? "surface" : "fgMuted"}
                  onClick={() => {
                    setActivePhotographer(null);
                    setShowAnonymous(!showAnonymous);
                  }}
                >
                  {tCommon("anonymous")}
                  <FilterChipCount>{anonymousCount}</FilterChipCount>
                </FilterChip>
              )}
            </Flex>
          )}

          <PhotoGrid
            photos={gridPhotos}
            layout="uniform"
            onPhotoClick={(photo) => {
              if (!selectionMode) setOpenPhotoId(photo.id);
            }}
            onDelete={selectionMode ? undefined : (photoId) => setDeleteTarget(photoId)}
            selectable={selectionMode}
            selectedIds={selectedIds}
            onToggleSelect={handleToggleSelect}
            awaitingPhotos={awaitingPhotos}
          />

          {/* Lightbox */}
          {openPhotoId && (
            <Lightbox
              photos={filteredPhotos.map((p) => ({
                id: p.id,
                url: p.displayUrl,
                photographerName: p.photographerName,
                placeholderDataUrl: p.placeholderDataUrl ?? null,
              }))}
              photoId={openPhotoId}
              onShow={setOpenPhotoId}
              // Escape reaches the view even while the confirmation is the one to close.
              onClose={() => (deleteTarget ? setDeleteTarget(null) : setOpenPhotoId(null))}
              onDownload={(photoId) =>
                fetch(`/api/events/${id}/photos/${photoId}/download`, { credentials: "include" })
              }
              onMissing={(photoId) => removePhotos([photoId])}
              onDelete={(photoId) => setDeleteTarget(photoId)}
            >
              {deletePhotoConfirmation}
            </Lightbox>
          )}

          {error && (
            <Text fontSize="13px" color="danger" mt="12px">
              {error}
            </Text>
          )}

          {detailsOpen && (
            <AlbumDetailsDialog
              eventId={event.id}
              details={event}
              onSaved={applySavedFields}
              onClose={() => setDetailsOpen(false)}
            />
          )}

          {uploadGuard.prompt}

          {/* Remove failed photos confirmation dialog */}
          <AlertDialog
            open={removeFailedOpen}
            title={t("processing.removeTitle", { count: uploadStatus.failed })}
            description={t("processing.removeDescription")}
            cancelLabel={tCommon("cancel")}
            confirmLabel={t("processing.remove")}
            destructive
            onCancel={() => setRemoveFailedOpen(false)}
            onConfirm={handleRemoveFailed}
          />

          {!openPhotoId && deletePhotoConfirmation}

          {/* Bulk delete confirmation dialog */}
          <AlertDialog
            open={bulkDeleteOpen}
            title={t("bulkDelete.title", { count: selectedIds.size })}
            description={t("bulkDelete.description", { count: selectedIds.size })}
            cancelLabel={tCommon("cancel")}
            confirmLabel={bulkDeleting ? "…" : t("bulkDelete.confirm", { count: selectedIds.size })}
            destructive
            onCancel={() => setBulkDeleteOpen(false)}
            onConfirm={handleBulkDelete}
          />

          {/* Bulk rename dialog */}
          <Dialog.Root
            open={bulkRenameOpen}
            placement="center"
            size="xs"
            onOpenChange={(e) => {
              if (!e.open) setBulkRenameOpen(false);
            }}
          >
            <Portal>
              <Dialog.Backdrop bg="rgba(9,9,11,.5)" backdropFilter="blur(3px)" />
              <Dialog.Positioner p="24px">
                <Dialog.Content
                  maxW="400px"
                  bg="surface"
                  borderWidth="1px"
                  borderColor="border"
                  borderRadius="14px"
                  boxShadow="0 20px 50px -12px rgba(0,0,0,.35)"
                >
                  <chakra.form onSubmit={handleBulkRename}>
                    <Dialog.Header pt="24px" px="24px" pb="0" display="block">
                      <Dialog.Title
                        fontSize="17px"
                        fontWeight="600"
                        letterSpacing="-.01em"
                        color="fg"
                        mb="6px"
                      >
                        {t("bulkRename.title")}
                      </Dialog.Title>
                      <Dialog.Description fontSize="14px" color="fgMuted" lineHeight="1.5">
                        {t("bulkRename.description", { count: selectedIds.size })}
                      </Dialog.Description>
                    </Dialog.Header>
                    <Dialog.Body px="24px" pt="18px" pb="0">
                      <Field.Root>
                        <Field.Label fontSize="13px" fontWeight="500" color="gray.700" mb="7px">
                          {t("bulkRename.label")}
                        </Field.Label>
                        <Input
                          autoFocus
                          value={bulkRenameName}
                          onChange={(e) => setBulkRenameName(e.target.value)}
                          placeholder={t("bulkRename.placeholder")}
                          h="40px"
                          borderRadius="control"
                          fontSize="14px"
                        />
                      </Field.Root>
                    </Dialog.Body>
                    <Dialog.Footer px="24px" pt="20px" pb="20px" gap="10px">
                      <Dialog.ActionTrigger asChild>
                        <Button
                          type="button"
                          variant="outline"
                          h="36px"
                          px="14px"
                          borderRadius="control"
                          borderColor="border"
                          bg="surface"
                          color="gray.600"
                          fontSize="14px"
                          fontWeight="500"
                          _hover={{ bg: "bg" }}
                        >
                          {tCommon("cancel")}
                        </Button>
                      </Dialog.ActionTrigger>
                      <Button
                        type="submit"
                        disabled={bulkRenaming}
                        h="36px"
                        px="16px"
                        borderRadius="control"
                        bg="fg"
                        color="surface"
                        fontSize="14px"
                        fontWeight="500"
                        _hover={{ bg: "gray.800" }}
                      >
                        {bulkRenaming ? "…" : t("bulkRename.apply")}
                      </Button>
                    </Dialog.Footer>
                  </chakra.form>
                </Dialog.Content>
              </Dialog.Positioner>
            </Portal>
          </Dialog.Root>

          <Dialog.Root
            open={qrOpen}
            onOpenChange={(e) => {
              if (!e.open) setQrOpen(false);
            }}
            placement="center"
            size="sm"
            scrollBehavior="inside"
          >
            <Portal>
              <Dialog.Backdrop bg="rgba(9,9,11,.5)" backdropFilter="blur(3px)" />
              <Dialog.Positioner p="16px">
                <Dialog.Content
                  maxW="400px"
                  maxH="calc(100dvh - 32px)"
                  bg="surface"
                  borderRadius="16px"
                  boxShadow="0 24px 60px -16px rgba(0,0,0,.4)"
                  overflow="hidden"
                >
                  <Dialog.Header px="22px" pt="20px" pb="0" justifyContent="space-between">
                    <Box>
                      <Dialog.Title fontSize="17px" fontWeight="600">
                        {t("qrTitle")}
                      </Dialog.Title>
                      <Dialog.Description fontSize="13px" color="fgMuted" mt="3px">
                        {t("qrSubtitle", { name: event.name })}
                      </Dialog.Description>
                    </Box>
                  </Dialog.Header>
                  <Dialog.Body px="22px" py="18px" textAlign="center">
                    <Box
                      display="inline-block"
                      p="12px"
                      bg="white"
                      borderWidth="1px"
                      borderColor="border"
                      borderRadius="card"
                    >
                      <chakra.img
                        src={`/api/events/${event.id}/qr?slug=${encodeURIComponent(event.slug)}`}
                        alt={t("qrTitle")}
                        w="220px"
                        h="220px"
                        display="block"
                        onLoad={() => setQrLoaded(true)}
                      />
                    </Box>
                    <Text
                      fontSize="12.5px"
                      fontFamily="mono"
                      color="fgMuted"
                      mt="12px"
                      wordBreak="break-all"
                    >
                      {shareLink}
                    </Text>
                    <Text fontSize="12.5px" color="fgSubtle" mt="8px">
                      {t("qrNoPasswordNote")}
                    </Text>
                  </Dialog.Body>
                  <Dialog.Footer px="22px" pb="20px" pt="4px" gap="8px" flexWrap="wrap">
                    <Dialog.ActionTrigger asChild>
                      <Button variant="outline" size="sm" borderRadius="control">
                        {tCommon("close")}
                      </Button>
                    </Dialog.ActionTrigger>
                    <Button asChild variant="outline" size="sm" borderRadius="control">
                      <a
                        href={`/api/events/${event.id}/qr?slug=${encodeURIComponent(event.slug)}`}
                        download={`${event.slug}-qr.png`}
                      >
                        {t("downloadQr")}
                      </a>
                    </Button>
                    <Button
                      size="sm"
                      colorPalette="accent"
                      borderRadius="control"
                      disabled={!qrLoaded}
                      onClick={() => window.print()}
                    >
                      {t("printQr")}
                    </Button>
                  </Dialog.Footer>
                </Dialog.Content>
              </Dialog.Positioner>
            </Portal>
          </Dialog.Root>
        </Box>
      </Box>

      {/* Print-only QR handout: contains only the album title, public gallery QR and link, never passwords or photos. */}
      <Box id="pixshar-qr-print-sheet">
        <Heading as="h1" fontSize="24px" fontWeight="600" mb="8px">
          {event.name}
        </Heading>
        <Text fontSize="14px" color="fgMuted" mb="20px">
          {t("qrSubtitle", { name: event.name })}
        </Text>
        <chakra.img
          src={`/api/events/${event.id}/qr?slug=${encodeURIComponent(event.slug)}`}
          alt={t("qrTitle")}
          w="280px"
          h="280px"
          display="block"
          mx="auto"
        />
        <Text fontSize="14px" fontFamily="mono" mt="16px" wordBreak="break-all">
          {shareLink}
        </Text>
        <Text fontSize="12.5px" color="fgMuted" mt="8px">
          {t("qrNoPasswordNote")}
        </Text>
      </Box>
    </>
  );
}
