"use client";

import { useState } from "react";
import { useRouter } from "next/navigation";
import { usePage } from "@inertiajs/react";
import { useTranslations } from "next-intl";
import {
  Box,
  Button,
  Card,
  Field,
  Flex,
  Heading,
  Input,
  Stack,
  Text,
  Textarea,
} from "@chakra-ui/react";
import { albumErrorMessage } from "@/lib/albumErrorMessage";
import { slugify } from "@/lib/slugify";

function randomCharacters(length: number): string {
  const alphabet = "abcdefghjkmnpqrstuvwxyz23456789";
  const bytes = new Uint8Array(length);
  if (typeof crypto !== "undefined" && crypto.getRandomValues) {
    crypto.getRandomValues(bytes);
  } else {
    for (let i = 0; i < bytes.length; i++) bytes[i] = Math.floor(Math.random() * 256);
  }
  return Array.from(bytes, (b) => alphabet[b % alphabet.length]).join("");
}

function generateGalleryPassword(): string {
  const raw = randomCharacters(12);
  return `${raw.slice(0, 4)}-${raw.slice(4, 8)}-${raw.slice(8, 12)}`;
}

export default function NewEventPage() {
  const t = useTranslations("admin.newEvent");
  const tFields = useTranslations("admin.albumFields");
  const { appOrigin } = usePage<{ appOrigin?: string }>().props;
  const [name, setName] = useState("");
  const [slug, setSlug] = useState("");
  const [slugEdited, setSlugEdited] = useState(false);
  // Share links are unique across the installation, so a fixed word would fail for a second album.
  const [fallbackSlug] = useState(() => `album-${randomCharacters(6)}`);
  const [description, setDescription] = useState("");
  const [password, setPassword] = useState(() => generateGalleryPassword());
  const [error, setError] = useState("");
  const [submitting, setSubmitting] = useState<"READY" | "DRAFT" | null>(null);
  const router = useRouter();

  const shareHost = (() => {
    const raw = (typeof window !== "undefined" ? window.location.origin : "") || appOrigin || "";
    try {
      return raw ? `${new URL(raw).host}/gallery/` : "/gallery/";
    } catch {
      return "/gallery/";
    }
  })();

  function handleNameChange(value: string) {
    setName(value);
    if (!slugEdited) {
      setSlug(slugify(value) || (value.trim() && fallbackSlug));
    }
  }

  function handleSlugChange(value: string) {
    const link = slugify(value);
    // Keep a separator that was just typed: the next word follows it. Quotes and accents are left
    // out because on many keyboards they are dead keys that the next letter replaces.
    setSlug(link && /[-_.&+\s]$/.test(value) ? `${link}-` : link);
    setSlugEdited(true);
  }

  async function submitWithStatus(status: "READY" | "DRAFT") {
    setError("");
    setSubmitting(status);

    try {
      const res = await fetch("/api/events", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        credentials: "include",
        body: JSON.stringify({ name, slug: slugify(slug), description, password, status }),
      });

      if (!res.ok) {
        setError(await albumErrorMessage(res, t("createFailed"), tFields));
        setSubmitting(null);
        return;
      }

      const event = await res.json();
      router.push(`/admin/events/${event.id}`);
    } catch {
      setError(t("createFailed"));
      setSubmitting(null);
    }
  }

  function handleSubmit(e: React.SubmitEvent<HTMLFormElement>) {
    e.preventDefault();
    const { submitter } = e.nativeEvent;
    const isDraft = submitter instanceof HTMLButtonElement && submitter.value === "DRAFT";
    if (!submitting) void submitWithStatus(isDraft ? "DRAFT" : "READY");
  }

  function handleInvalid(e: React.InvalidEvent<HTMLFormElement>) {
    const input = e.target;
    if (!(input instanceof HTMLInputElement)) return;
    const { name: field } = input;
    if (field !== "name" && field !== "slug" && field !== "password") return;

    e.preventDefault();
    if (input === e.currentTarget.querySelector("input:invalid")) {
      setError(tFields(`required.${field}`));
      input.focus();
    }
  }

  return (
    <Box minH="100vh" bg="gray.50" animation="pxFade .35s ease both">
      <Box maxW="620px" mx="auto" px={{ base: "16px", sm: "28px" }} pt="30px" pb="48px">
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
        <Heading as="h1" fontSize="25px" fontWeight="600" letterSpacing="-.025em" m="0 0 5px">
          {t("title")}
        </Heading>
        <Text fontSize="14.5px" color="fgMuted" m="0 0 26px">
          {t("subtitle")}
        </Text>
        <Card.Root
          bg="surface"
          borderWidth="1px"
          borderColor="border"
          borderRadius="14px"
          boxShadow="0 1px 3px rgba(0,0,0,.05)"
        >
          <Card.Body px="24px" py="26px">
            <form
              id="new-event"
              onSubmit={handleSubmit}
              onInvalid={handleInvalid}
              onChange={() => setError("")}
            >
              {/* Enter should create the event rather than activate Save draft. */}
              <button type="submit" hidden disabled={submitting !== null} />
              <Stack gap="18px">
                <Field.Root required>
                  <Field.Label fontSize="13.5px" fontWeight="500" mb="7px">
                    {tFields("name")}
                  </Field.Label>
                  <Input
                    name="name"
                    value={name}
                    onChange={(e) => handleNameChange(e.target.value)}
                    placeholder={t("namePlaceholder")}
                    h="40px"
                    fontSize="14px"
                    borderRadius="control"
                  />
                </Field.Root>

                <Field.Root required>
                  <Field.Label fontSize="13.5px" fontWeight="500" mb="7px">
                    {tFields("slug")}
                  </Field.Label>
                  <Text
                    fontSize="12.5px"
                    fontFamily="mono"
                    color="fgMuted"
                    overflowWrap="anywhere"
                    mb="6px"
                  >
                    {shareHost}
                  </Text>
                  <Input
                    name="slug"
                    value={slug}
                    onChange={(e) => handleSlugChange(e.target.value)}
                    onBlur={() => setSlug(slugify(slug))}
                    placeholder={t("slugPlaceholder")}
                    pattern="[a-z0-9\-]+"
                    h="40px"
                    fontSize="13px"
                    fontFamily="mono"
                    borderRadius="control"
                  />
                  <Field.HelperText fontSize="12.5px" color="fgSubtle" mt="6px">
                    {t("slugHint")}
                  </Field.HelperText>
                </Field.Root>

                <Field.Root>
                  <Field.Label fontSize="13.5px" fontWeight="500" mb="7px">
                    {tFields("description")}{" "}
                    <Text as="span" color="fgSubtle" fontWeight="400">
                      {t("optional")}
                    </Text>
                  </Field.Label>
                  <Textarea
                    value={description}
                    onChange={(e) => setDescription(e.target.value)}
                    placeholder={t("descriptionPlaceholder")}
                    minH="74px"
                    resize="vertical"
                    fontSize="14px"
                    lineHeight="1.5"
                    borderRadius="control"
                  />
                </Field.Root>

                <Field.Root required>
                  <Field.Label fontSize="13.5px" fontWeight="500" mb="7px">
                    {tFields("password")}
                  </Field.Label>
                  <Flex gap="8px" w="100%">
                    <Input
                      name="password"
                      type="text"
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      placeholder={t("passwordPlaceholder")}
                      h="40px"
                      fontSize="14px"
                      fontFamily="mono"
                      borderRadius="control"
                      flex="1"
                      minW="0"
                    />
                    <Button
                      type="button"
                      variant="outline"
                      h="40px"
                      px="12px"
                      borderRadius="control"
                      borderColor="border"
                      bg="surface"
                      color="fg"
                      fontSize="13px"
                      flexShrink={0}
                      onClick={() => {
                        setPassword(generateGalleryPassword());
                        setError("");
                      }}
                    >
                      {t("generatePassword")}
                    </Button>
                  </Flex>
                </Field.Root>
                {error && (
                  <Text role="alert" fontSize="13px" color="danger">
                    {error}
                  </Text>
                )}
              </Stack>
            </form>
          </Card.Body>
        </Card.Root>
        <Flex justify="flex-end" gap="10px" mt="20px" wrap="wrap">
          <Button
            onClick={() => router.push("/admin")}
            variant="outline"
            h="40px"
            px="16px"
            borderRadius="control"
            bg="surface"
            borderColor="border"
            color="fg"
            fontSize="14px"
            fontWeight="500"
            transition="background .15s"
            _hover={{ bg: "bg" }}
          >
            {t("cancelButton")}
          </Button>
          <Button
            type="submit"
            form="new-event"
            value="DRAFT"
            disabled={submitting !== null}
            variant="outline"
            h="40px"
            px="16px"
            borderRadius="control"
            bg="surface"
            borderColor="border"
            color="fg"
            fontSize="14px"
            fontWeight="500"
            transition="background .15s"
            _hover={{ bg: "bg" }}
          >
            {submitting === "DRAFT" ? t("savingDraft") : t("saveDraft")}
          </Button>
          <Button
            type="submit"
            form="new-event"
            disabled={submitting !== null}
            colorPalette="accent"
            h="40px"
            px="18px"
            borderRadius="control"
            fontSize="14px"
            fontWeight="500"
            boxShadow="0 1px 2px rgba(0,0,0,.08)"
          >
            {submitting === "READY" ? t("creating") : t("createButton")}
          </Button>
        </Flex>
      </Box>
    </Box>
  );
}
