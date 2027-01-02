"use client";

import { useEffect, useRef, useState } from "react";
import { useTranslations } from "next-intl";
import {
  Alert,
  Box,
  Button,
  chakra,
  Dialog,
  Field,
  Flex,
  Input,
  Portal,
  Text,
} from "@chakra-ui/react";
import RefusedFiles, { selectFiles, type RefusedFile } from "./RefusedFiles";
import UploadTray, { markCancelledUploads, type UploadItem, type UploadPhase } from "./UploadTray";
import { useUploadGuard } from "./useUploadGuard";
import {
  GuestNameRequiredError,
  UploadBlockedError,
  presignedUpload,
  type UploadBlock,
} from "../lib/uploadClient";
import { useTransferSpeed } from "../lib/useTransferSpeed";

interface UploadModalProps {
  galleryName: string;
  uploadURL: string;
  nameRequired: boolean;
  getPolicyVersion: () => number;
  onNameRequired: (version: number) => void;
  onClose: () => void;
}

export default function UploadModal({
  galleryName,
  uploadURL,
  nameRequired,
  getPolicyVersion,
  onNameRequired,
  onClose,
}: UploadModalProps) {
  const t = useTranslations("upload.modal");
  const tCommon = useTranslations("common");
  const tUploadBlock = useTranslations("upload.blocked");
  const [name, setName] = useState("");
  const [namePolicyChanged, setNamePolicyChanged] = useState(false);
  const [uploadBlock, setUploadBlock] = useState<UploadBlock | null>(null);
  const fileRef = useRef<HTMLInputElement>(null);
  const [queue, setQueue] = useState<UploadItem[]>([]);
  const [refused, setRefused] = useState<RefusedFile[]>([]);
  const [showDetails, setShowDetails] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [uploadPhase, setUploadPhase] = useState<UploadPhase>("idle");
  const uploading = uploadPhase !== "idle";
  const [waitSeconds, setWaitSeconds] = useState(0);
  const abortRef = useRef(false);
  const { bytesPerSecond, onSent } = useTransferSpeed(
    uploadPhase === "uploading" && waitSeconds === 0,
  );
  const guard = useUploadGuard(uploadPhase === "uploading", abortRef);

  useEffect(() => {
    if (!nameRequired) setNamePolicyChanged(false);
  }, [nameRequired]);

  const total = queue.length;
  const pendingItems = queue.filter(
    (q) => q.status === "queued" || q.status === "cancelled" || q.status === "error",
  );
  const actionableCount = pendingItems.length;
  const canClose = submitted && total > 0 && !uploading && actionableCount === 0;
  const awaitingConfirmation = queue.some((q) => q.status === "staged");

  const submitLabel =
    uploadPhase === "uploading"
      ? t(waitSeconds > 0 ? "waiting" : "uploading")
      : actionableCount > 0
        ? t("uploadCount", { count: actionableCount })
        : t("chooseFirst");

  const fileMapRef = useRef<Map<string, File>>(new Map());

  function addFilesWithMap(fileList: FileList | null) {
    if (!fileList) return;
    const selection = selectFiles(fileList, fileMapRef.current);
    setRefused(selection.refused);
    setQueue((prev) => [...prev, ...selection.accepted]);
  }

  async function runUploadItems(itemsToRun: UploadItem[]) {
    if (uploading) return;
    const uploadItems = itemsToRun
      .map((it) => {
        const file = fileMapRef.current.get(it.id);
        return file ? { uid: it.id, file } : null;
      })
      .filter((x): x is { uid: string; file: File } => x !== null);
    if (uploadItems.length === 0) return;

    const targetIds = new Set(uploadItems.map((it) => it.uid));
    abortRef.current = false;
    setNamePolicyChanged(false);
    setUploadBlock(null);
    setSubmitted(true);
    setUploadPhase("uploading");
    setQueue((prev) =>
      prev.map((q) => (targetIds.has(q.id) ? { ...q, status: "queued", progress: 0 } : q)),
    );

    const policyVersion = getPolicyVersion();
    try {
      await presignedUpload({
        items: uploadItems,
        initUrl: `${uploadURL}/init`,
        completeUrl: `${uploadURL}/complete`,
        photographerName: name.trim() || undefined,
        shouldAbort: () => abortRef.current,
        onWait: setWaitSeconds,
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
      if (error instanceof GuestNameRequiredError) {
        onNameRequired(policyVersion);
        setNamePolicyChanged(true);
      }
      setQueue((prev) =>
        prev.map((q) =>
          targetIds.has(q.id) && (q.status === "queued" || q.status === "uploading")
            ? { ...q, status: "error" as const, progress: 0 }
            : q,
        ),
      );
    } finally {
      if (abortRef.current) setQueue((prev) => markCancelledUploads(prev, targetIds));
      setUploadPhase("idle");
    }
  }

  function doUpload() {
    if (nameRequired && !name.trim()) return;
    void runUploadItems(pendingItems);
  }

  function handleCancel() {
    abortRef.current = true;
    setUploadPhase("stopping");
  }

  function handleClear() {
    setUploadBlock(null);
    setQueue([]);
    setRefused([]);
    setNamePolicyChanged(false);
    fileMapRef.current.clear();
    setSubmitted(false);
  }

  function handleRetry() {
    if (nameRequired && !name.trim()) return;
    void runUploadItems(queue.filter((q) => q.status === "error"));
  }

  return (
    <Dialog.Root
      open
      placement="center"
      size="sm"
      closeOnInteractOutside={!uploading}
      onOpenChange={(e) => {
        if (e.open) return;
        if (uploadPhase === "uploading") guard.ask(onClose);
        else onClose();
      }}
    >
      <Portal>
        <Dialog.Backdrop bg="rgba(9,9,11,.5)" backdropFilter="blur(3px)" />
        <Dialog.Positioner p="24px">
          <Dialog.Content
            maxW="460px"
            bg="surface"
            borderRadius="16px"
            boxShadow="0 30px 70px -20px rgba(0,0,0,.5)"
            overflow="hidden"
          >
            <Dialog.Header pt="20px" px="22px" pb="0" justifyContent="space-between" gap="12px">
              <Box>
                <Dialog.Title fontSize="18px" fontWeight="600" letterSpacing="-.01em">
                  {t("title")}
                </Dialog.Title>
                <Dialog.Description fontSize="13.5px" color="fgMuted" mt="5px">
                  {t("subtitle", { galleryName })}
                </Dialog.Description>
              </Box>
              <Dialog.CloseTrigger
                aria-label={tCommon("close")}
                position="static"
                display="flex"
                alignItems="center"
                justifyContent="center"
                flexShrink={0}
                w="32px"
                h="32px"
                borderRadius="control"
                bg="bg"
                color="gray.600"
                cursor="pointer"
                transition="background .15s"
                _hover={{ bg: "border" }}
              >
                <svg
                  width="16"
                  height="16"
                  viewBox="0 0 24 24"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2.2"
                >
                  <path d="M18 6 6 18M6 6l12 12" />
                </svg>
              </Dialog.CloseTrigger>
            </Dialog.Header>

            <Dialog.Body pt="18px" px="22px" pb="22px">
              {namePolicyChanged &&
                nameRequired &&
                !name.trim() &&
                actionableCount > 0 &&
                !uploading && (
                  <Alert.Root colorPalette="orange" variant="subtle" mb="4">
                    <Alert.Indicator />
                    <Alert.Description>{t("namePolicyChanged")}</Alert.Description>
                  </Alert.Root>
                )}
              <Field.Root mb="16px" required={nameRequired}>
                <Field.Label fontSize="13px" fontWeight="500">
                  {t(nameRequired ? "nameRequiredLabel" : "nameLabel")}
                </Field.Label>
                <Input
                  value={name}
                  onChange={(e) => {
                    setName(e.target.value);
                    if (e.target.value.trim()) setNamePolicyChanged(false);
                  }}
                  borderRadius="control"
                />
                <Field.HelperText>
                  {t(nameRequired ? "nameRequiredHelp" : "namePlaceholder")}
                </Field.HelperText>
              </Field.Root>

              <chakra.input
                type="file"
                accept="image/*"
                multiple
                ref={fileRef}
                onChange={(e) => {
                  addFilesWithMap(e.currentTarget.files);
                  e.currentTarget.value = "";
                }}
                display="none"
              />
              <chakra.button
                type="button"
                w="full"
                onDragOver={(event) => {
                  event.preventDefault();
                  event.dataTransfer.dropEffect = "copy";
                }}
                onDrop={(event) => {
                  event.preventDefault();
                  addFilesWithMap(event.dataTransfer.files);
                }}
                onClick={() => fileRef.current?.click()}
                borderWidth="1.5px"
                borderStyle="dashed"
                borderColor="gray.300"
                borderRadius="11px"
                bg="gray.50"
                px="18px"
                py="24px"
                textAlign="center"
                cursor="pointer"
                transition="all .15s"
                mb="14px"
                _hover={{ borderColor: "accent", bg: "accent.subtle" }}
              >
                <Flex
                  as="span"
                  w="40px"
                  h="40px"
                  borderRadius="10px"
                  bg="accent.subtle"
                  color="accent"
                  align="center"
                  justify="center"
                  mx="auto"
                  mb="11px"
                >
                  <svg
                    width="19"
                    height="19"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  >
                    <path d="M12 17V3m0 0L7 8m5-5 5 5" />
                    <path d="M5 17v2a2 2 0 0 0 2 2h10a2 2 0 0 0 2-2v-2" />
                  </svg>
                </Flex>
                <Text as="span" display="block" fontSize="14px" fontWeight="500" mb="2px">
                  {t("chooseTap")}
                </Text>
                <Text as="span" display="block" fontSize="12px" color="fgSubtle">
                  {t("chooseDrag")}
                </Text>
              </chakra.button>

              <RefusedFiles files={refused} />

              {uploadBlock && (
                <Alert.Root status="warning" mb="12px" borderRadius="card">
                  <Alert.Indicator />
                  <Alert.Description>{tUploadBlock(uploadBlock)}</Alert.Description>
                </Alert.Root>
              )}

              {total > 0 && (
                <UploadTray
                  queue={queue}
                  phase={uploadPhase}
                  waitSeconds={waitSeconds}
                  bytesPerSecond={bytesPerSecond}
                  showDetails={showDetails}
                  onToggleDetails={() => setShowDetails((s) => !s)}
                  onClear={handleClear}
                  onCancel={handleCancel}
                  onRetry={handleRetry}
                  size="small"
                  retryDisabled={nameRequired && !name.trim()}
                />
              )}

              {/* Disclaimer during active upload */}
              {uploadPhase === "uploading" && (
                <Flex
                  align="center"
                  gap="8px"
                  mt="12px"
                  px="10px"
                  py="8px"
                  bg="accent.subtle"
                  borderRadius="control"
                  borderWidth="1px"
                  borderColor="accent.muted"
                  color="accent"
                >
                  <svg
                    width="14"
                    height="14"
                    viewBox="0 0 24 24"
                    fill="none"
                    stroke="currentColor"
                    strokeWidth="2"
                    strokeLinecap="round"
                    strokeLinejoin="round"
                  >
                    <circle cx="12" cy="12" r="10" />
                    <path d="M12 16v-4M12 8h.01" />
                  </svg>
                  <Text fontSize="12px" fontWeight="500" color="accent.800">
                    {t("staying")}
                  </Text>
                </Flex>
              )}

              {/* Button: Upload or Close */}
              {canClose ? (
                <Button
                  onClick={onClose}
                  colorPalette={awaitingConfirmation ? "gray" : "green"}
                  w="100%"
                  h="42px"
                  mt="14px"
                  borderRadius="9px"
                  fontSize="14px"
                  fontWeight="500"
                >
                  {tCommon("close")}
                </Button>
              ) : (
                <Button
                  onClick={doUpload}
                  disabled={actionableCount === 0 || uploading || (nameRequired && !name.trim())}
                  colorPalette="accent"
                  w="100%"
                  h="42px"
                  mt="14px"
                  borderRadius="9px"
                  fontSize="14px"
                  fontWeight="500"
                >
                  {submitLabel}
                </Button>
              )}
              {guard.prompt}
            </Dialog.Body>
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}
