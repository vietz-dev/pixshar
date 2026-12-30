"use client";

import { useState } from "react";
import Link from "next/link";
import { usePage } from "@inertiajs/react";
import { useTranslations } from "next-intl";
import { Alert, Box, Button, Card, Field, Flex, Input, Stack, Text } from "@chakra-ui/react";

export default function ForgotPasswordPage() {
  const t = useTranslations("auth.forgotPassword");
  const { hostedMode } = usePage<{ hostedMode?: boolean }>().props;
  const [email, setEmail] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [sent, setSent] = useState(false);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    setLoading(true);
    try {
      const res = await fetch("/api/auth/request-password-reset", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ email: email.trim() }),
      });
      if (!res.ok) {
        const data = (await res.json().catch(() => ({}))) as { message?: string; error?: string };
        throw new Error(data.message || data.error || t("failed"));
      }
      setSent(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : t("failed"));
    } finally {
      setLoading(false);
    }
  }

  return (
    <Flex minH="100vh" align="center" justify="center" px="20px" py="40px" bgImage="authCover">
      <Box w="100%" maxW="400px" animation="pxRise .5s ease both">
        <Stack align="center" gap="10px" mb="24px">
          <Text fontSize="22px" fontWeight="600" letterSpacing="-.02em">
            {t("title")}
          </Text>
          <Text fontSize="14px" color="fgMuted" textAlign="center">
            {t("subtitle")}
          </Text>
        </Stack>

        <Card.Root bg="surface" borderColor="border" borderRadius="card">
          <Card.Body px="24px" py="26px">
            {!hostedMode ? (
              <Stack gap="16px">
                <Text fontSize="14px" color="fgMuted">
                  {t("failed")}
                </Text>
                <Link href="/auth/login">
                  <Button w="100%" variant="outline" borderRadius="control">
                    {t("backToSignIn")}
                  </Button>
                </Link>
              </Stack>
            ) : sent ? (
              <Stack gap="16px">
                <Alert.Root status="success" borderRadius="control">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title fontSize="14px">{t("sentTitle")}</Alert.Title>
                    <Alert.Description fontSize="13px">{t("sentBody")}</Alert.Description>
                  </Alert.Content>
                </Alert.Root>
                <Link href="/auth/login">
                  <Button w="100%" colorPalette="accent" borderRadius="control">
                    {t("backToSignIn")}
                  </Button>
                </Link>
              </Stack>
            ) : (
              <form onSubmit={handleSubmit}>
                <Stack gap="16px">
                  <Field.Root required invalid={!!error}>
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

        <Flex justify="center" mt="18px">
          <Link href="/auth/login">
            <Text fontSize="13px" color="fgMuted" _hover={{ color: "fg" }}>
              {t("backToSignIn")}
            </Text>
          </Link>
        </Flex>
      </Box>
    </Flex>
  );
}
