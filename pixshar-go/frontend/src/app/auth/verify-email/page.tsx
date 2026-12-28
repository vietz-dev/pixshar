"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useTranslations } from "next-intl";
import {
  Alert,
  Box,
  Button,
  Card,
  Field,
  Flex,
  Input,
  Spinner,
  Stack,
  Text,
} from "@chakra-ui/react";

export default function VerifyEmailPage() {
  const t = useTranslations("auth.verifyEmail");
  const token =
    typeof window !== "undefined"
      ? (new URLSearchParams(window.location.search).get("token") ?? "")
      : "";
  const [status, setStatus] = useState<"checking" | "ready" | "success" | "error">(
    token ? "checking" : "error",
  );
  const [message, setMessage] = useState(token ? "" : t("failedBody"));
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [linkInvalid, setLinkInvalid] = useState(!token);
  const [checkAttempt, setCheckAttempt] = useState(0);

  // Non-mutating GET checks whether the link is still live before asking the mailbox holder for a password.
  useEffect(() => {
    if (!token) return;
    fetch(`/api/auth/verify-email?token=${encodeURIComponent(token)}`, {
      headers: { Accept: "application/json" },
    })
      .then(async (res) => {
        if (!res.ok) {
          const data = (await res.json().catch(() => ({}))) as {
            message?: string;
            error?: string;
            code?: string;
          };
          if (data.code === "INVALID_TOKEN") {
            setLinkInvalid(true);
            setMessage(data.message || data.error || t("failedBody"));
            setStatus("error");
            return;
          }
          throw new Error("Verification check failed");
        }
        setMessage("");
        setLinkInvalid(false);
        setStatus("ready");
        return true;
      })
      .catch(() => {
        setStatus("error");
        setMessage(t("checkFailed"));
      });
  }, [token, t, checkAttempt]);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setMessage("");
    setLinkInvalid(false);
    if (password !== confirmPassword) {
      setMessage(t("passwordMismatch"));
      return;
    }
    setSubmitting(true);
    try {
      const res = await fetch("/api/auth/verify-email", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token, password }),
      });
      if (!res.ok) {
        const data = (await res.json().catch(() => ({}))) as {
          message?: string;
          error?: string;
          code?: string;
        };
        if (data.code === "INVALID_TOKEN") {
          setLinkInvalid(true);
        }
        throw new Error(data.message || data.error || t("failedBody"));
      }
      setStatus("success");
    } catch (err) {
      setMessage(err instanceof Error ? err.message : t("failedBody"));
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Flex minH="100vh" align="center" justify="center" px="20px" py="40px" bgImage="authCover">
      <Box w="100%" maxW="400px" animation="pxRise .5s ease both">
        <Card.Root bg="surface" borderColor="border" borderRadius="card">
          <Card.Body px="24px" py="28px">
            {status === "checking" && (
              <Stack align="center" gap="12px" py="12px">
                <Spinner color="accent" />
                <Text fontSize="14px" color="fgMuted">
                  {t("verifying")}
                </Text>
              </Stack>
            )}
            {status === "ready" && (
              <form onSubmit={handleSubmit}>
                <Stack gap="16px">
                  <Box>
                    <Text fontSize="19px" fontWeight="600" letterSpacing="-.02em">
                      {t("setPasswordTitle")}
                    </Text>
                    <Text fontSize="13.5px" color="fgMuted" mt="4px">
                      {t("setPasswordSubtitle")}
                    </Text>
                  </Box>
                  <Field.Root required>
                    <Field.Label fontSize="13px" fontWeight="500">
                      {t("passwordLabel")}
                    </Field.Label>
                    <Input
                      type="password"
                      required
                      minLength={8}
                      value={password}
                      onChange={(e) => setPassword(e.target.value)}
                      placeholder="••••••••"
                      borderRadius="control"
                    />
                  </Field.Root>
                  <Field.Root required invalid={!!message}>
                    <Field.Label fontSize="13px" fontWeight="500">
                      {t("confirmPasswordLabel")}
                    </Field.Label>
                    <Input
                      type="password"
                      required
                      minLength={8}
                      value={confirmPassword}
                      onChange={(e) => setConfirmPassword(e.target.value)}
                      placeholder="••••••••"
                      borderRadius="control"
                    />
                    <Field.ErrorText fontSize="12.5px">{message}</Field.ErrorText>
                  </Field.Root>
                  <Button
                    type="submit"
                    disabled={submitting}
                    colorPalette="accent"
                    borderRadius="control"
                  >
                    {submitting ? t("submitting") : t("submit")}
                  </Button>
                  {linkInvalid && (
                    <Link href="/auth/signup">
                      <Button w="100%" variant="outline" borderRadius="control">
                        {t("requestNewLink")}
                      </Button>
                    </Link>
                  )}
                </Stack>
              </form>
            )}
            {status === "success" && (
              <Stack gap="16px">
                <Alert.Root status="success" borderRadius="control">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title fontSize="14px">{t("successTitle")}</Alert.Title>
                    <Alert.Description fontSize="13px">{t("successBody")}</Alert.Description>
                  </Alert.Content>
                </Alert.Root>
                <Link href="/auth/login?verified=1">
                  <Button w="100%" colorPalette="accent" borderRadius="control">
                    {t("signIn")}
                  </Button>
                </Link>
              </Stack>
            )}
            {status === "error" && (
              <Stack gap="16px">
                <Alert.Root status="error" borderRadius="control">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title fontSize="14px">{t("failedTitle")}</Alert.Title>
                    <Alert.Description fontSize="13px">{message}</Alert.Description>
                  </Alert.Content>
                </Alert.Root>
                {linkInvalid ? (
                  <Link href="/auth/signup">
                    <Button w="100%" colorPalette="accent" borderRadius="control">
                      {t("requestNewLink")}
                    </Button>
                  </Link>
                ) : (
                  <Button
                    w="100%"
                    colorPalette="accent"
                    borderRadius="control"
                    onClick={() => {
                      setStatus("checking");
                      setCheckAttempt((attempt) => attempt + 1);
                    }}
                  >
                    {t("retryCheck")}
                  </Button>
                )}
                <Link href="/auth/login">
                  <Button w="100%" variant="outline" borderRadius="control">
                    {t("backToSignIn")}
                  </Button>
                </Link>
              </Stack>
            )}
          </Card.Body>
        </Card.Root>
      </Box>
    </Flex>
  );
}
