"use client";

import { useEffect, useState, useCallback, useMemo, useRef } from "react";
import { useParams, useRouter } from "next/navigation";
import { useTranslations } from "next-intl";
import { Alert, Box, Button, Flex, Heading, HStack, Spinner, Text } from "@chakra-ui/react";
import { FilterChip, FilterChipCount } from "../../../../components/ui/filter-chip";
import PhotoGrid from "../../../../components/PhotoGrid";
import Lightbox from "../../../../components/Lightbox";
import UploadModal from "../../../../components/UploadModal";
import DownloadButton from "../../../../components/DownloadButton";
import type { AlbumArchive } from "../../../../components/DownloadPanel";
import { toaster } from "@/components/ui/toaster";
import { type LoadRetry, loadRetry, useLoadRetry } from "@/lib/loadRetry";
import { byAlbumOrder } from "../../../../lib/photoOrder";

interface GalleryPhoto {
  id: string;
  photographerName: string | null;
  thumbUrl: string;
  displayUrl: string;
  status: string;
  placeholderDataUrl: string | null;
  createdAt: string;
  uploadPosition: number;
}

interface PhotoCounts {
  total: number;
  pending: number;
  processed: number;
  failed: number;
}

interface GalleryData {
  id: string;
  slug: string;
  name: string;
  description: string | null;
  guestNameRequired: boolean;
  photos: GalleryPhoto[];
  photoCounts?: PhotoCounts;
}

export default function GalleryViewPage() {
  const t = useTranslations("gallery.view");
  const tCommon = useTranslations("common");
  const params = useParams();
  const router = useRouter();
  // The owner's Preview shows this page for an event id, using the owner session instead of a gallery cookie.
  const { id: eventId, slug } = params;
  const galleryURL = eventId ? `/api/events/${eventId}/preview` : `/api/gallery/${slug}`;
  const photosURL = eventId ? `/api/events/${eventId}/photos` : `/api/gallery/${slug}/photos`;
  const streamURL = eventId
    ? `/api/upload/events/${eventId}/photos/status/stream`
    : `${photosURL}/stream`;
  const uploadURL = eventId
    ? `/api/upload/events/${eventId}/photos`
    : `/api/gallery/${slug}/upload`;
  const [gallery, setGallery] = useState<GalleryData | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState("");
  const [retry, setRetry] = useState<LoadRetry>(null);
  const [layout, setLayout] = useState<"masonry" | "uniform">("masonry");
  const [isMobile, setIsMobile] = useState(false);
  const [openPhotoId, setOpenPhotoId] = useState<string | null>(null);
  const [uploadModalOpen, setUploadModalOpen] = useState(false);
  const refreshPolicyRef = useRef<() => void>(() => {});
  const [photoCounts, setPhotoCounts] = useState<PhotoCounts>({
    total: 0,
    pending: 0,
    processed: 0,
    failed: 0,
  });
  const [activePhotographer, setActivePhotographer] = useState<string | null>(null);
  const [ownerArchive, setOwnerArchive] = useState<AlbumArchive>();
  const streamedPhotosRef = useRef<Map<string, { photo: GalleryPhoto; seq: number }>>(new Map());
  const removedPhotosRef = useRef<Map<string, number>>(new Map());
  const fetchGenRef = useRef(0);
  const authorizedGenRef = useRef(0);
  const eventSeqRef = useRef(0);
  const lastStatusSeqRef = useRef(0);
  const revokedRef = useRef(false);
  const policySeqRef = useRef(0);
  const policyRef = useRef<boolean | null>(null);

  const cacheKey = `gallery_cache_${slug}`;

  const fetchGallery = useCallback(
    (background = false) => {
      if (revokedRef.current) return;
      const gen = ++fetchGenRef.current;
      const requestStartSeq = eventSeqRef.current;
      const policyStartSeq = policySeqRef.current;
      // Always verify authorization with the server before rendering gallery media; remove any legacy cache entry.
      try {
        sessionStorage.removeItem(cacheKey);
      } catch {
        // ignore sessionStorage errors
      }
      fetch(galleryURL, { credentials: "include" })
        .then((res) => {
          if (revokedRef.current) return null;
          if (res.status === 401 || res.status === 403 || res.status === 404) {
            if (gen < authorizedGenRef.current) return null;
            revokedRef.current = true;
            fetchGenRef.current += 1;
            streamedPhotosRef.current.clear();
            setGallery(null);
            setPhotoCounts({ total: 0, pending: 0, processed: 0, failed: 0 });
            setLoading(false);
            if (!eventId && authorizedGenRef.current > 0) {
              toaster.create({ type: "info", title: t("enterPasswordAgain") });
            }
            router.replace(
              !eventId ? `/gallery/${slug}` : res.status === 401 ? "/auth/login" : "/admin",
            );
            return null;
          }
          if (res.status === 429) {
            if (gen === fetchGenRef.current) setRetry(loadRetry(res));
            return null;
          }
          if (!res.ok) throw new Error(t("loadFailed"));
          return res.json() as Promise<GalleryData>;
        })
        .then((data) => {
          if (!data || revokedRef.current) return;
          authorizedGenRef.current = Math.max(authorizedGenRef.current, gen);
          if (gen !== fetchGenRef.current) return;
          // Retain photos received from photo-new after this HTTP request started so an older snapshot cannot clobber them.
          // The same snapshot may still hold photos removed since, which must not come back.
          const photos = data.photos.filter(
            (p) => (removedPhotosRef.current.get(p.id) ?? 0) <= requestStartSeq,
          );
          const incomingIds = new Set(photos.map((p) => p.id));
          const newerStreamed: GalleryPhoto[] = [];
          for (const entry of streamedPhotosRef.current.values()) {
            if (entry.seq > requestStartSeq && !incomingIds.has(entry.photo.id)) {
              newerStreamed.push(entry.photo);
            }
          }
          const merged = {
            ...data,
            photos: [...newerStreamed, ...photos].sort(byAlbumOrder),
          };
          setError("");
          setRetry(null);
          if (policySeqRef.current !== policyStartSeq && policyRef.current !== null) {
            merged.guestNameRequired = policyRef.current;
          } else {
            policyRef.current = merged.guestNameRequired;
            policySeqRef.current += 1;
          }
          setGallery(merged);
          if (data.photoCounts && lastStatusSeqRef.current <= requestStartSeq) {
            setPhotoCounts(data.photoCounts);
          }
          setLoading(false);
          return true;
        })
        .catch(() => {
          if (revokedRef.current || gen !== fetchGenRef.current) return;
          setRetry(null);
          if (!background) setError(t("loadFailed"));
          setLoading(false);
        });
    },
    [slug, eventId, galleryURL, t, cacheKey, router],
  );

  useEffect(() => {
    revokedRef.current = false;
    fetchGallery();
  }, [fetchGallery]);

  useEffect(() => {
    const check = () => setIsMobile(window.innerWidth < 640);
    check();
    window.addEventListener("resize", check);
    return () => window.removeEventListener("resize", check);
  }, []);

  const removePhotos = useCallback((ids: string[]) => {
    const seq = ++eventSeqRef.current;
    for (const id of ids) {
      removedPhotosRef.current.set(id, seq);
      streamedPhotosRef.current.delete(id);
    }
    const removed = new Set(ids);
    setGallery((prev) =>
      prev ? { ...prev, photos: prev.photos.filter((p) => !removed.has(p.id)) } : prev,
    );
  }, []);

  // Live feed: new and removed photos and server-confirmed processing counts appear without a refresh.
  const galleryLoaded = !!gallery;
  useLoadRetry(retry, () => fetchGallery(galleryLoaded));

  useEffect(() => {
    if (!galleryLoaded || revokedRef.current) return;
    const es = new EventSource(streamURL, { withCredentials: true });
    // Reconcile on connect and reconnect so photos processed during a gap are never missed.
    es.addEventListener("open", () => {
      fetchGallery(true);
    });
    es.addEventListener("photo-status", (e) => {
      if (revokedRef.current) return;
      const next = JSON.parse(e.data) as PhotoCounts;
      lastStatusSeqRef.current = ++eventSeqRef.current;
      setPhotoCounts(next);
    });
    es.addEventListener("photo-new", (e) => {
      if (revokedRef.current) return;
      const p = JSON.parse(e.data) as {
        id: string;
        thumbUrl: string;
        displayUrl: string;
        photographerName: string | null;
        placeholderDataUrl: string | null;
        createdAt: string;
        uploadPosition: number;
      };
      const photo: GalleryPhoto = {
        id: p.id,
        photographerName: p.photographerName,
        thumbUrl: p.thumbUrl,
        displayUrl: p.displayUrl,
        status: "PROCESSED",
        placeholderDataUrl: p.placeholderDataUrl ?? null,
        createdAt: p.createdAt,
        uploadPosition: p.uploadPosition,
      };
      const seq = ++eventSeqRef.current;
      streamedPhotosRef.current.set(p.id, { photo, seq });
      setGallery((prev) => {
        if (!prev || prev.photos.some((x) => x.id === p.id)) return prev;
        return { ...prev, photos: [photo, ...prev.photos].sort(byAlbumOrder) };
      });
    });
    es.addEventListener("photo-removed", (e) => {
      if (revokedRef.current) return;
      removePhotos((JSON.parse(e.data) as { ids: string[] }).ids);
    });
    // Only the owner's stream carries ZIP states; a guest's download button opens its own.
    es.addEventListener("download-status", (e) => {
      const archive = JSON.parse(e.data) as AlbumArchive;
      if (archive.quality === "DISPLAY") setOwnerArchive(archive);
    });
    es.addEventListener("error", () => {
      // Revalidate authorization on stream failure without blanking transient network errors.
      fetchGallery(true);
    });
    return () => es.close();
  }, [streamURL, galleryLoaded, fetchGallery, removePhotos]);

  useEffect(() => {
    if (!uploadModalOpen || !slug) return;
    let active = true;
    let timer: number;
    let controller: AbortController;
    let inFlight = false;
    let urgent = false;
    const refreshPolicy = () => {
      inFlight = true;
      const seq = policySeqRef.current;
      controller = new AbortController();
      const timeout = window.setTimeout(() => controller.abort(), 10000);
      fetch(`/api/gallery/${slug}/upload/policy`, {
        credentials: "include",
        cache: "no-store",
        signal: controller.signal,
      })
        .then((response) => {
          // The photo stream can be refused or stalled, so an open upload dialog also notices a revoked session.
          if ([401, 403, 404].includes(response.status)) fetchGallery(true);
          if (!response.ok) throw new Error("Policy unavailable");
          return response.json() as Promise<{ guestNameRequired: boolean }>;
        })
        .then((policy) => {
          if (!active || revokedRef.current || seq !== policySeqRef.current) return;
          policySeqRef.current += 1;
          policyRef.current = policy.guestNameRequired;
          setGallery((prev) =>
            prev ? { ...prev, guestNameRequired: policy.guestNameRequired } : prev,
          );
        })
        .catch(() => {})
        .finally(() => {
          window.clearTimeout(timeout);
          inFlight = false;
          if (active) {
            if (urgent) {
              urgent = false;
              refreshPolicy();
            } else {
              timer = window.setTimeout(refreshPolicy, 2000);
            }
          }
        });
    };
    refreshPolicyRef.current = () => {
      if (inFlight) urgent = true;
      else {
        window.clearTimeout(timer);
        refreshPolicy();
      }
    };
    refreshPolicy();
    return () => {
      active = false;
      refreshPolicyRef.current = () => {};
      controller.abort();
      window.clearTimeout(timer);
    };
  }, [slug, uploadModalOpen, fetchGallery]);

  const processedPhotos = useMemo(
    () => (gallery?.photos ?? []).filter((p) => p.status === "PROCESSED"),
    [gallery],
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

  const filteredPhotos = useMemo(
    () =>
      activePhotographer
        ? processedPhotos.filter((p) => p.photographerName === activePhotographer)
        : processedPhotos,
    [processedPhotos, activePhotographer],
  );

  // A photographer whose last photo is removed loses the chip that would clear the filter.
  useEffect(() => {
    if (activePhotographer && !photographers.includes(activePhotographer)) {
      setActivePhotographer(null);
    }
  }, [photographers, activePhotographer]);

  if (loading) {
    return (
      <Flex
        as="output"
        minH="100vh"
        align="center"
        justify="center"
        gap="10px"
        px="24px"
        color={retry ? "fgMuted" : "fgSubtle"}
      >
        {retry && <Spinner size="sm" color="accent" flexShrink={0} />}
        {retry ? t("busy") : tCommon("loading")}
      </Flex>
    );
  }
  if (error) {
    return (
      <Flex
        minH="100vh"
        direction="column"
        align="center"
        justify="center"
        gap="16px"
        px="24px"
        textAlign="center"
      >
        <Text role="alert" color="danger">
          {error}
        </Text>
        <Button
          variant="outline"
          borderRadius="control"
          onClick={() => {
            setError("");
            setLoading(true);
            fetchGallery();
          }}
        >
          {tCommon("tryAgain")}
        </Button>
      </Flex>
    );
  }
  if (!gallery) return null;

  const photoCountLabel = activePhotographer
    ? t("photoCountFiltered", { filtered: filteredPhotos.length, total: processedPhotos.length })
    : t("photoCount", { count: processedPhotos.length });

  const layoutItems = [
    { key: "masonry" as const, label: t("photoSizeLarge") },
    { key: "uniform" as const, label: t("photoSizeSmall") },
  ];

  return (
    <Box minH="100vh" bg="surface" animation="pxFade .35s ease both">
      {/* Hero */}
      <Flex position="relative" h="300px" bgImage="cover" align="flex-end">
        <Box
          position="absolute"
          inset="0"
          bgImage="linear-gradient(180deg,rgba(15,15,18,.05) 0%,rgba(15,15,18,.5) 100%)"
        />
        <Flex
          position="relative"
          w="100%"
          maxW="1100px"
          mx="auto"
          px={{ base: "16px", sm: "28px" }}
          pb="26px"
          justify="space-between"
          align="flex-end"
          gap="16px"
          wrap="wrap"
        >
          <Box>
            <Text
              fontSize="11.5px"
              letterSpacing=".2em"
              textTransform="uppercase"
              color="rgba(255,255,255,.85)"
              fontWeight="500"
              mb="9px"
            >
              {t("eventLabel")}
            </Text>
            <Heading
              as="h1"
              fontFamily="serif"
              fontWeight="300"
              fontSize="40px"
              lineHeight="1.06"
              color="white"
              m="0"
              letterSpacing="-.01em"
              textShadow="0 2px 18px rgba(0,0,0,.3)"
            >
              {gallery.name}
            </Heading>
            <Text fontSize="13.5px" color="rgba(255,255,255,.85)" mt="13px">
              {gallery.description || t("descriptionFallback")} · {photoCountLabel}
            </Text>
          </Box>
          <Button
            onClick={() => setUploadModalOpen(true)}
            variant="plain"
            h="40px"
            px="16px"
            gap="7px"
            borderRadius="9px"
            bg="surface"
            color="fg"
            fontSize="13.5px"
            fontWeight="500"
            boxShadow="0 4px 14px -4px rgba(0,0,0,.3)"
            transition="transform .15s"
            _hover={{ transform: "translateY(-1px)", bg: "surface" }}
          >
            <svg
              width="16"
              height="16"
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
            {t("uploadButton")}
          </Button>
        </Flex>
      </Flex>

      {/* Sticky toolbar */}
      <Box
        position="sticky"
        top="0"
        zIndex={9}
        bg="rgba(255,255,255,.9)"
        backdropFilter="blur(10px)"
        borderBottomWidth="1px"
        borderBottomColor="border"
        px={{ base: "16px", sm: "28px" }}
        py="11px"
      >
        {/* Row 1: count + controls */}
        <Flex align="center" justify="space-between" gap="14px" wrap="wrap">
          <Text fontSize="13.5px" color="gray.600" fontWeight="500">
            {photoCountLabel}
          </Text>
          <HStack gap="10px">
            <DownloadButton
              slug={gallery.slug}
              eventId={eventId}
              preview={!!eventId}
              archive={ownerArchive}
              photoCount={processedPhotos.length}
              emptyState={
                photoCounts.pending > 0
                  ? "processing"
                  : photoCounts.failed > 0
                    ? "no-downloads"
                    : "empty"
              }
            />
            {!isMobile && (
              <HStack gap="7px">
                <Text fontSize="12.5px" color="fgSubtle">
                  {t("photoSize")}
                </Text>
                <HStack
                  gap="3px"
                  bg="bg"
                  borderWidth="1px"
                  borderColor="border"
                  borderRadius="9px"
                  p="3px"
                >
                  {layoutItems.map((l) => {
                    const active = layout === l.key;
                    return (
                      <Button
                        key={l.key}
                        onClick={() => setLayout(l.key)}
                        variant="plain"
                        h="28px"
                        px="11px"
                        gap="6px"
                        borderRadius="7px"
                        fontSize="12.5px"
                        fontWeight="500"
                        bg={active ? "surface" : "transparent"}
                        color={active ? "fg" : "fgMuted"}
                        boxShadow={active ? "0 1px 2px rgba(0,0,0,.1)" : "none"}
                        transition="all .15s"
                        _hover={{ color: "fg" }}
                      >
                        {l.label}
                      </Button>
                    );
                  })}
                </HStack>
              </HStack>
            )}
          </HStack>
        </Flex>

        {/* Row 2: photographer filter chips */}
        {photographers.length > 0 && (
          <Flex
            gap="6px"
            wrap="wrap"
            pt="9px"
            mt="9px"
            borderTopWidth="1px"
            borderTopColor="gray.100"
          >
            <FilterChip
              active={activePhotographer === null}
              onClick={() => setActivePhotographer(null)}
            >
              {t("filterAll")}
              <FilterChipCount>{processedPhotos.length}</FilterChipCount>
            </FilterChip>
            {photographers.map((name) => {
              const active = activePhotographer === name;
              return (
                <FilterChip
                  key={name}
                  active={active}
                  onClick={() => setActivePhotographer(active ? null : name)}
                >
                  {name}
                  <FilterChipCount>{photographerCounts.get(name)}</FilterChipCount>
                </FilterChip>
              );
            })}
          </Flex>
        )}
      </Box>

      {/* Photos */}
      <Box maxW="1100px" mx="auto" px={{ base: "16px", sm: "24px" }} pt="20px" pb="44px">
        {photoCounts.pending > 0 && (
          <Alert.Root status="info" borderRadius="card" mb="16px">
            <Spinner size="sm" color="accent" />
            <Alert.Description fontSize="13.5px">{t("processingUpload")}</Alert.Description>
          </Alert.Root>
        )}
        {photoCounts.pending === 0 && photoCounts.failed > 0 && (
          <Alert.Root status="error" borderRadius="card" mb="16px">
            <Alert.Indicator />
            <Alert.Description fontSize="13.5px">
              {t("failedUpload", { count: photoCounts.failed })}
            </Alert.Description>
          </Alert.Root>
        )}
        {(filteredPhotos.length > 0 || (photoCounts.pending === 0 && photoCounts.failed === 0)) && (
          <PhotoGrid
            photos={filteredPhotos.map((p) => ({
              id: p.id,
              thumbUrl: p.thumbUrl,
              displayUrl: p.displayUrl,
              photographerName: p.photographerName,
              status: p.status,
              placeholderDataUrl: p.placeholderDataUrl,
            }))}
            layout={isMobile ? "uniform" : layout}
            onPhotoClick={(photo) => setOpenPhotoId(photo.id)}
          />
        )}
      </Box>

      {/* Lightbox */}
      {openPhotoId && (
        <Lightbox
          // A new photographer name can take the open photo out of the filter, which is not a removal.
          photos={processedPhotos
            .filter(
              (p) =>
                !activePhotographer ||
                p.photographerName === activePhotographer ||
                p.id === openPhotoId,
            )
            .map((p) => ({
              id: p.id,
              url: p.displayUrl,
              photographerName: p.photographerName,
              placeholderDataUrl: p.placeholderDataUrl ?? null,
            }))}
          photoId={openPhotoId}
          onShow={setOpenPhotoId}
          onClose={() => setOpenPhotoId(null)}
          onDownload={async (photoId) => {
            const res = await fetch(`${photosURL}/${photoId}/download`, {
              credentials: "include",
            });
            // The live feed can lag or be down, so the refusal itself also removes the photo.
            if (res.status === 404) removePhotos([photoId]);
            const data = await res.json();
            if (!res.ok) throw new Error(data.error || "Download failed");
            return data.url;
          }}
        />
      )}

      {/* Upload modal */}
      {uploadModalOpen && (
        <UploadModal
          galleryName={gallery.name}
          uploadURL={uploadURL}
          nameRequired={gallery.guestNameRequired}
          getPolicyVersion={() => policySeqRef.current}
          onNameRequired={(version) => {
            if (version === policySeqRef.current) {
              policySeqRef.current += 1;
              policyRef.current = true;
              setGallery((prev) => (prev ? { ...prev, guestNameRequired: true } : prev));
            }
            refreshPolicyRef.current();
          }}
          onClose={() => {
            setUploadModalOpen(false);
            fetchGallery(true);
          }}
        />
      )}
    </Box>
  );
}
