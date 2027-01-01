"use client";

import { useState } from "react";
import { useTranslations } from "next-intl";
import {
  Button,
  chakra,
  Dialog,
  Field,
  Input,
  Portal,
  Stack,
  Text,
  Textarea,
} from "@chakra-ui/react";
import { toaster } from "@/components/ui/toaster";
import { albumErrorMessage } from "@/lib/albumErrorMessage";

export interface AlbumDetails {
  name: string;
  description: string | null;
}

interface AlbumDetailsDialogProps {
  eventId: string;
  details: AlbumDetails;
  onSaved: (details: AlbumDetails) => void;
  onClose: () => void;
}

export default function AlbumDetailsDialog({
  eventId,
  details,
  onSaved,
  onClose,
}: AlbumDetailsDialogProps) {
  const t = useTranslations("admin.eventDetail.details");
  const tFields = useTranslations("admin.albumFields");
  const tNew = useTranslations("admin.newEvent");
  const tCommon = useTranslations("common");
  const [name, setName] = useState(details.name);
  const [description, setDescription] = useState(details.description ?? "");
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    setSaving(true);
    try {
      const res = await fetch(`/api/events/${eventId}`, {
        method: "PATCH",
        credentials: "include",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: name.trim(), description: description.trim() }),
      });
      if (!res.ok) {
        setError(await albumErrorMessage(res, t("failed"), tFields));
        return;
      }
      const saved = (await res.json()) as AlbumDetails;
      onSaved({ name: saved.name, description: saved.description });
      toaster.create({ type: "success", title: t("saved") });
      onClose();
    } catch {
      setError(t("failed"));
    } finally {
      setSaving(false);
    }
  }

  return (
    <Dialog.Root
      open
      placement="center"
      size="sm"
      onOpenChange={(e) => {
        if (!e.open) onClose();
      }}
    >
      <Portal>
        <Dialog.Backdrop bg="rgba(9,9,11,.5)" backdropFilter="blur(3px)" />
        <Dialog.Positioner p="24px">
          <Dialog.Content
            maxW="460px"
            bg="surface"
            borderWidth="1px"
            borderColor="border"
            borderRadius="14px"
            boxShadow="0 20px 50px -12px rgba(0,0,0,.35)"
          >
            <chakra.form onSubmit={handleSubmit} onChange={() => setError("")}>
              <Dialog.Header pt="24px" px="24px" pb="0">
                <Dialog.Title fontSize="17px" fontWeight="600" letterSpacing="-.01em" color="fg">
                  {t("edit")}
                </Dialog.Title>
              </Dialog.Header>
              <Dialog.Body px="24px" pt="18px" pb="0">
                <Stack gap="18px">
                  <Field.Root>
                    <Field.Label fontSize="13px" fontWeight="500" color="gray.700" mb="7px">
                      {tFields("name")}
                    </Field.Label>
                    <Input
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      h="40px"
                      borderRadius="control"
                      fontSize="14px"
                    />
                  </Field.Root>
                  <Field.Root>
                    <Field.Label fontSize="13px" fontWeight="500" color="gray.700" mb="7px">
                      {tFields("description")}{" "}
                      <Text as="span" color="fgSubtle" fontWeight="400">
                        {tNew("optional")}
                      </Text>
                    </Field.Label>
                    <Textarea
                      value={description}
                      onChange={(e) => setDescription(e.target.value)}
                      placeholder={tNew("descriptionPlaceholder")}
                      minH="74px"
                      resize="vertical"
                      fontSize="14px"
                      lineHeight="1.5"
                      borderRadius="control"
                    />
                  </Field.Root>
                  {error && (
                    <Text role="alert" fontSize="13px" color="danger">
                      {error}
                    </Text>
                  )}
                </Stack>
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
                  disabled={saving || !name.trim()}
                  colorPalette="accent"
                  h="36px"
                  px="16px"
                  borderRadius="control"
                  fontSize="14px"
                  fontWeight="500"
                >
                  {saving ? t("saving") : t("save")}
                </Button>
              </Dialog.Footer>
            </chakra.form>
          </Dialog.Content>
        </Dialog.Positioner>
      </Portal>
    </Dialog.Root>
  );
}
