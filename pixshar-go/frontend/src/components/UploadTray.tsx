"use client";

import { useMemo } from "react";
import { useFormatter, useTranslations } from "next-intl";
import type { ItemStatus } from "../lib/uploadClient";
import {
  AbsoluteCenter,
  Box,
  Button,
  Flex,
  Progress,
  ProgressCircle,
  Text,
} from "@chakra-ui/react";

export interface UploadItem {
  id: string;
  name: string;
  size: number;
  status: ItemStatus | "cancelled";
  progress: number;
  tint: string;
}

export type UploadPhase = "idle" | "uploading" | "stopping";

export function markCancelledUploads(
  queue: UploadItem[],
  targetIds: ReadonlySet<string>,
): UploadItem[] {
  return queue.map((item) =>
    targetIds.has(item.id) && item.status === "queued" ? { ...item, status: "cancelled" } : item,
  );
}

interface UploadTrayProps {
  queue: UploadItem[];
  phase: UploadPhase;
  waitSeconds: number;
  /** Measured, and null while there is nothing to go by. */
  bytesPerSecond: number | null;
  showDetails: boolean;
  onToggleDetails: () => void;
  onClear: () => void;
  onCancel: () => void;
  onRetry: () => void;
  onContinue?: () => void;
  size?: "small" | "large";
  retryDisabled?: boolean;
}

export const TINTS = Array.from({ length: 10 }, (_, i) => `tint.${i + 1}`);

export function randomTint() {
  return TINTS[Math.floor(Math.random() * TINTS.length)];
}

const STATUS_COLOR: Record<UploadItem["status"], string> = {
  done: "success",
  error: "danger",
  uploading: "accent",
  staged: "accent",
  skipped: "cyan.600",
  queued: "fgSubtle",
  cancelled: "fgMuted",
};

const STATUS_ORDER: Record<UploadItem["status"], number> = {
  error: 0,
  uploading: 1,
  staged: 1,
  queued: 2,
  cancelled: 3,
  done: 4,
  skipped: 5,
};

export default function UploadTray({
  queue,
  phase,
  waitSeconds,
  bytesPerSecond,
  showDetails,
  onToggleDetails,
  onClear,
  onCancel,
  onRetry,
  onContinue,
  size = "large",
  retryDisabled = false,
}: UploadTrayProps) {
  const t = useTranslations("upload.tray");
  const format = useFormatter();
  const isSmall = size === "small";

  const { done, staged, err, queued, skipped, cancelled, pct, bytesLeft } = useMemo(() => {
    let done = 0,
      staged = 0,
      err = 0,
      queued = 0,
      skipped = 0,
      cancelled = 0,
      processed = 0,
      bytesLeft = 0;
    for (const it of queue) {
      if (it.status === "done") {
        done++;
        processed += 100;
      } else if (it.status === "staged") {
        staged++;
        processed += 100;
      } else if (it.status === "skipped") {
        skipped++;
        processed += 100;
      } else if (it.status === "error") {
        err++;
        processed += 100;
      } else if (it.status === "uploading") {
        processed += it.progress;
        bytesLeft += it.size * (1 - it.progress / 100);
      } else if (it.status === "cancelled") {
        cancelled++;
      } else {
        queued++;
        bytesLeft += it.size;
      }
    }
    const pct = queue.length ? processed / (queue.length * 100) : 0;
    return { done, staged, err, queued, skipped, cancelled, pct, bytesLeft };
  }, [queue]);

  const total = queue.length;
  const active = phase !== "idle";
  const stopping = phase === "stopping";
  const waiting = !stopping && waitSeconds > 0;
  const stopped = !active && cancelled > 0;
  const pendingSelection = !active && queued > 0;
  const awaitingConfirmation = !active && staged > 0;
  const showProgress = active || stopped || pendingSelection;
  const pctRounded = Math.round(pct * 100);
  const fmt = (n: number) => n.toLocaleString();

  function timeLeft(seconds: number): string {
    const unit = (value: number, name: "second" | "minute" | "hour") =>
      format.number(value, { style: "unit", unit: name, unitDisplay: "long" });
    // Steps of five seconds keep the last minute readable.
    const rounded = Math.ceil(seconds / 5) * 5;
    if (rounded < 60) return unit(rounded, "second");
    const minutes = Math.ceil(seconds / 60);
    if (minutes < 60) return unit(minutes, "minute");
    const hours = unit(Math.floor(minutes / 60), "hour");
    return minutes % 60 > 0 ? `${hours} ${unit(minutes % 60, "minute")}` : hours;
  }

  function speedLabel(rate: number): string {
    return rate >= 1_000_000
      ? format.number(rate / 1_000_000, {
          style: "unit",
          unit: "megabyte-per-second",
          maximumFractionDigits: 1,
        })
      : format.number(rate / 1_000, {
          style: "unit",
          unit: "kilobyte-per-second",
          maximumFractionDigits: 0,
        });
  }

  const title = stopping
    ? t("stoppingTitle")
    : waiting
      ? t("waitingTitle")
      : active
        ? t("uploadingTitle", { done: done + staged, total })
        : stopped
          ? t("stoppedTitle")
          : awaitingConfirmation
            ? t("confirmingTitle", { count: staged })
            : pendingSelection
              ? t("selectedTitle", { count: queued })
              : err > 0
                ? t("uploadedWithFailedTitle", { done: fmt(done), failed: err })
                : t("allUploadedTitle", { total });

  const subtitle = stopping
    ? null
    : waiting
      ? t("waitingSubtitle", { seconds: waitSeconds })
      : active
        ? bytesPerSecond && bytesLeft > 0
          ? t("timeLeft", {
              time: timeLeft(bytesLeft / bytesPerSecond),
              speed: speedLabel(bytesPerSecond),
            })
          : t("estimating")
        : stopped
          ? t("stoppedSubtitle", { done, notUploaded: cancelled + queued + err, skipped })
          : awaitingConfirmation
            ? t("confirmingSubtitle", { count: staged })
            : pendingSelection
              ? t("selectedSubtitle")
              : err > 0
                ? t("retryNeededSubtitle")
                : skipped > 0
                  ? t("alreadyInGallerySubtitle", { count: skipped })
                  : t("addedNowSubtitle");

  const ringPalette = showProgress
    ? "accent"
    : err > 0
      ? "red"
      : awaitingConfirmation
        ? "accent"
        : "green";

  const CAP = 60;
  const sorted = useMemo(
    () => queue.slice().sort((a, b) => STATUS_ORDER[a.status] - STATUS_ORDER[b.status]),
    [queue],
  );
  const rows = sorted.slice(0, CAP);
  const overflow = total - rows.length;

  const ringSize = isSmall ? 34 : 40;
  const strokeW = isSmall ? 4.5 : 4;
  const ringFont = isSmall ? "10px" : "11px";
  const checkSize = isSmall ? 16 : 18;
  const padX = isSmall ? "12px" : "15px";
  const padY = isSmall ? "11px" : "14px";
  const titleSize = isSmall ? "12.5px" : "13.5px";
  const subSize = isSmall ? "11.5px" : "12px";
  const btnH = isSmall ? "27px" : "30px";
  const btnPad = isSmall ? "9px" : "11px";
  const btnFont = isSmall ? "11.5px" : "12.5px";
  const errPadX = isSmall ? "12px" : "15px";
  const errPadY = isSmall ? "9px" : "10px";
  const errFont = isSmall ? "11.5px" : "12.5px";
  const rowPadX = isSmall ? "12px" : "15px";
  const rowPadY = isSmall ? "7px" : "8px";
  const rowFont = isSmall ? "11.5px" : "12.5px";
  const thumbSize = isSmall ? "24px" : "28px";
  const thumbRadius = isSmall ? "5px" : "6px";
  const statusFont = isSmall ? "11px" : "11.5px";
  const ovFont = isSmall ? "11px" : "12px";
  const gap = isSmall ? "11px" : "13px";
  const maxH = isSmall ? "150px" : "228px";

  function statusLabel(status: UploadItem["status"], progress: number): string {
    switch (status) {
      case "done":
        return t("statusDone");
      case "error":
        return t("statusFailed");
      case "uploading":
        return `${Math.round(progress)}%`;
      case "staged":
        return t("statusConfirming");
      case "skipped":
        return t("statusAlreadyUploaded");
      case "cancelled":
        return t("statusNotUploaded");
      default:
        return t("statusQueued");
    }
  }

  return (
    <Box
      bg="surface"
      borderWidth="1px"
      borderColor="border"
      borderRadius="card"
      overflow="hidden"
      mb="22px"
      boxShadow="0 1px 3px rgba(0,0,0,.04)"
    >
      <Flex align="center" gap={gap} px={padX} py={padY} flexWrap={{ base: "wrap", sm: "nowrap" }}>
        {/* Ring */}
        <ProgressCircle.Root
          value={pctRounded}
          colorPalette={ringPalette}
          w={`${ringSize}px`}
          h={`${ringSize}px`}
          flexShrink={0}
        >
          <ProgressCircle.Circle css={{ "--size": `${ringSize}px`, "--thickness": `${strokeW}px` }}>
            <ProgressCircle.Track stroke="gray.100" />
            <ProgressCircle.Range strokeLinecap="round" />
          </ProgressCircle.Circle>
          <AbsoluteCenter>
            {showProgress ? (
              <Text
                fontSize={ringFont}
                fontWeight="600"
                color="gray.700"
                fontVariantNumeric="tabular-nums"
              >
                {pctRounded}%
              </Text>
            ) : (
              <Box color="colorPalette.solid" data-testid="upload-result-mark">
                <svg
                  width={checkSize}
                  height={checkSize}
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2.6"
                  strokeLinecap="round"
                  strokeLinejoin="round"
                >
                  {err > 0 ? (
                    <path d="M12 5v8M12 19h.01" />
                  ) : awaitingConfirmation ? (
                    <>
                      <circle cx="12" cy="12" r="9" />
                      <path d="M12 7v5l3 2" />
                    </>
                  ) : (
                    <path d="M20 6 9 17l-5-5" />
                  )}
                </svg>
              </Box>
            )}
          </AbsoluteCenter>
        </ProgressCircle.Root>

        <Box
          as="output"
          flex="1"
          minW="0"
          flexBasis={{ base: `calc(100% - ${ringSize}px - ${gap})`, sm: "0" }}
        >
          <Text
            as="span"
            display="block"
            fontSize={titleSize}
            fontWeight="600"
            letterSpacing="-.01em"
          >
            {title}
          </Text>
          {subtitle && (
            // Figures that change every second would be announced every second.
            <Text
              as="span"
              display="block"
              fontSize={subSize}
              color="fgMuted"
              mt="2px"
              aria-live={active ? "off" : undefined}
            >
              {subtitle}
              {stopped && awaitingConfirmation && (
                <Box as="span" display="block">
                  {t("confirmingSubtitle", { count: staged })}
                </Box>
              )}
            </Text>
          )}
        </Box>

        <Button
          onClick={onToggleDetails}
          aria-label={t("detailsButton")}
          aria-expanded={showDetails}
          variant="outline"
          h={btnH}
          px={btnPad}
          borderRadius="7px"
          borderColor="border"
          bg="surface"
          color="gray.700"
          fontSize={btnFont}
          fontWeight="500"
          gap="5px"
          _hover={{ bg: "bg" }}
        >
          {showDetails ? "↑" : "↓"}
          <Box
            display="inline-flex"
            transform={showDetails ? "rotate(180deg)" : "none"}
            transition="transform .2s"
          >
            <svg
              width="13"
              height="13"
              viewBox="0 0 24 24"
              fill="none"
              stroke="currentColor"
              strokeWidth="2.2"
            >
              <path d="m6 9 6 6 6-6" />
            </svg>
          </Box>
        </Button>

        {!stopping && (
          <Button
            onClick={active ? onCancel : onClear}
            variant="subtle"
            colorPalette={active ? "red" : "gray"}
            h={btnH}
            px="12px"
            borderRadius="7px"
            fontSize={btnFont}
            fontWeight="500"
          >
            {active ? t("cancelButton") : t("clearButton")}
          </Button>
        )}
        {stopped && onContinue && (
          <Button
            onClick={onContinue}
            colorPalette="accent"
            h={btnH}
            px="12px"
            borderRadius="control"
            fontSize={btnFont}
            fontWeight="500"
          >
            {t("continueButton")}
          </Button>
        )}
      </Flex>

      {/* Progress bar */}
      <Progress.Root value={pctRounded} colorPalette={ringPalette} shape="square">
        <Progress.Track h="4px" bg="gray.100">
          <Progress.Range transition="width .3s ease, background-color .3s ease" />
        </Progress.Track>
      </Progress.Root>

      {/* Error banner */}
      {err > 0 && (
        <Flex
          align="center"
          gap="9px"
          px={errPadX}
          py={errPadY}
          bg="red.50"
          borderTopWidth="1px"
          borderTopColor="red.100"
          color="danger"
        >
          <svg
            width="15"
            height="15"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
          >
            <circle cx="12" cy="12" r="9" />
            <path d="M12 8v4M12 16h.01" />
          </svg>
          <Text flex="1" fontSize={errFont} fontWeight="500">
            {t("failedCount", { count: err })}
          </Text>
          <Button
            onClick={onRetry}
            disabled={active || retryDisabled}
            variant="outline"
            h={isSmall ? "25px" : "27px"}
            px={isSmall ? "9px" : "11px"}
            borderRadius="6px"
            borderColor="red.200"
            bg="surface"
            color="danger"
            fontSize={isSmall ? "11px" : "12px"}
            fontWeight="600"
            _hover={{ bg: "red.50" }}
          >
            {t("retryButton")}
          </Button>
        </Flex>
      )}

      {/* Details rows */}
      {showDetails && (
        <Box
          className="pxscroll"
          maxH={maxH}
          overflowY="auto"
          borderTopWidth="1px"
          borderTopColor="gray.100"
        >
          {rows.map((u) => (
            <Flex
              key={u.id}
              align="center"
              gap={isSmall ? "9px" : "11px"}
              px={rowPadX}
              py={rowPadY}
              borderBottomWidth="1px"
              borderBottomColor="gray.50"
            >
              <Box
                w={thumbSize}
                h={thumbSize}
                borderRadius={thumbRadius}
                bg={u.tint}
                flexShrink={0}
                position="relative"
                overflow="hidden"
              >
                {u.status === "uploading" && (
                  <Box
                    position="absolute"
                    inset="0"
                    bgImage="linear-gradient(100deg,transparent 30%,rgba(255,255,255,.55) 50%,transparent 70%)"
                    backgroundSize="200% 100%"
                    animation="pxShimmer 1.1s linear infinite"
                  />
                )}
              </Box>
              <Text
                flex="1"
                minW="0"
                fontSize={rowFont}
                fontWeight="500"
                whiteSpace="nowrap"
                overflow="hidden"
                textOverflow="ellipsis"
              >
                {u.name}
              </Text>
              <Text
                fontSize={statusFont}
                fontWeight="500"
                color={STATUS_COLOR[u.status]}
                flexShrink={0}
                fontVariantNumeric="tabular-nums"
              >
                {statusLabel(u.status, u.progress)}
              </Text>
            </Flex>
          ))}
          {overflow > 0 && (
            <Text px={rowPadX} py={rowPadY} fontSize={ovFont} color="fgSubtle" textAlign="center">
              {t("overflow", { count: fmt(overflow) })}
            </Text>
          )}
        </Box>
      )}
    </Box>
  );
}
