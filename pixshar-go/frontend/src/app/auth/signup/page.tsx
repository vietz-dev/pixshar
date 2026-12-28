"use client";

import { useState } from "react";
import Link from "next/link";
import { usePage } from "@inertiajs/react";
import { useTranslations } from "next-intl";
import { Alert, Box, Button, Card, Field, Flex, Input, Stack, Text } from "@chakra-ui/react";

export default function SignupPage() {
  const t = useTranslations("auth.signup");
  const { hostedMode } = usePage<{ hostedMode?: boolean }>().props;
  const [name, setName] = useState("");
  const [email, setEmail] = useState("");
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [submitted, setSubmitted] = useState(false);
  const [resending, setResending] = useState(false);
  const [resent, setResent] = useState(false);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    if (password !== confirmPassword) {
      setError(t("passwordMismatch"));
      return;
    }
    setLoading(true);
    try {
      const res = await fetch("/api/auth/sign-up/email", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ name: name.trim(), email: email.trim(), password }),
      });
      if (!res.ok) {
        const data = (await res.json().catch(() => ({}))) as { message?: string; error?: string };
        throw new Error(data.message || data.error || t("failed"));
      }
      setSubmitted(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("failed"));
    } finally {
      setLoading(false);
    }
  }

  async function handleResend() {
    setResending(true);
    setResent(false);
    setError("");
    try {
      const res = await fetch("/api/auth/send-verification-email", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email: email.trim() }),
      });
      if (!res.ok) {
        const data = (await res.json().catch(() => ({}))) as { message?: string };
        throw new Error(data.message || t("resendFailed"));
      }
      setResent(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("resendFailed"));
    } finally {
      setResending(false);
    }
  }

  return (
    <Flex minH="100vh" align="center" justify="center" px="20px" py="40px" bgImage="authCover">
      <Box w="100%" maxW="400px" animation="pxRise .5s ease both">
        <Stack align="center" gap="12px" mb="26px">
          <Flex
            w="46px"
            h="46px"
            borderRadius="13px"
            bg="accent"
            align="center"
            justify="center"
            boxShadow="0 6px 20px -6px rgba(37,99,235,.6)"
          >
            <svg
              width="24"
              height="24"
              viewBox="0 0 24 24"
              fill="none"
              stroke="white"
              strokeWidth="2"
              strokeLinecap="round"
              strokeLinejoin="round"
            >
              <rect x="3" y="3" width="18" height="18" rx="3" />
              <circle cx="8.5" cy="8.5" r="1.8" />
              <path d="m21 15-4.5-4.5L7 20" />
            </svg>
          </Flex>
          <Box textAlign="center">
            <Text fontSize="22px" fontWeight="600" letterSpacing="-.02em">
              {t("title")}
            </Text>
            <Text fontSize="14px" color="fgMuted" mt="3px">
              {t("subtitle")}
            </Text>
          </Box>
        </Stack>

        <Card.Root
          bg="surface"
          borderColor="border"
          borderRadius="card"
          boxShadow="0 1px 3px rgba(0,0,0,.05)"
        >
          <Card.Body px="24px" py="26px">
            {!hostedMode ? (
              <Stack gap="16px">
                <Text fontSize="14px" color="fgMuted">
                  {t("disabledNotice")}
                </Text>
                <Link href="/auth/login">
                  <Button w="100%" colorPalette="accent" borderRadius="control">
                    {t("signIn")}
                  </Button>
                </Link>
              </Stack>
            ) : submitted ? (
              <Stack gap="16px">
                <Alert.Root status="success" borderRadius="control">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title fontSize="14px">{t("checkEmailTitle")}</Alert.Title>
                    <Alert.Description fontSize="13px">
                      {t("checkEmailBody", { email })}
                    </Alert.Description>
                  </Alert.Content>
                </Alert.Root>
                {error && (
                  <Alert.Root status="error" borderRadius="control">
                    <Alert.Indicator />
                    <Alert.Description fontSize="13px">{error}</Alert.Description>
                  </Alert.Root>
                )}
                <Button
                  variant="outline"
                  onClick={handleResend}
                  disabled={resending}
                  borderRadius="control"
                >
                  {resent ? t("resent") : t("resend")}
                </Button>
                <Link href="/auth/login">
                  <Button w="100%" colorPalette="accent" borderRadius="control">
                    {t("signIn")}
                  </Button>
                </Link>
              </Stack>
            ) : (
              <form onSubmit={handleSubmit}>
                <Stack gap="15px">
                  <Field.Root>
                    <Field.Label fontSize="13px" fontWeight="500">
                      {t("nameLabel")}
                    </Field.Label>
                    <Input
                      value={name}
                      onChange={(e) => setName(e.target.value)}
                      placeholder={t("namePlaceholder")}
                      borderRadius="control"
                    />
                  </Field.Root>
                  <Field.Root required>
                    <Field.Label fontSize="13px" fontWeight="500">
                      {t("emailLabel")}
                    </Field.Label>
                    <Input
                      type="email"
                      required
                      value={email}
                      onChange={(e) => setEmail(e.target.value)}
                      borderRadius="control"
                    />
                  </Field.Root>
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
                  <Field.Root required invalid={!!error}>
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
                    <Field.ErrorText fontSize="12.5px">{error}</Field.ErrorText>
                  </Field.Root>
                  <Button
                    type="submit"
                    disabled={loading}
                    colorPalette="accent"
                    borderRadius="control"
                  >
                    {loading ? t("submitting") : t("submit")}
                  </Button>
                </Stack>
              </form>
            )}
          </Card.Body>
        </Card.Root>

        {hostedMode && (
          <Flex justify="center" gap="6px" mt="18px" fontSize="13px" color="fgMuted">
            <Text>{t("haveAccount")}</Text>
            <Link href="/auth/login">
              <Text as="span" color="accent" fontWeight="500">
                {t("signIn")}
              </Text>
            </Link>
          </Flex>
        )}
      </Box>
    </Flex>
  );
}
