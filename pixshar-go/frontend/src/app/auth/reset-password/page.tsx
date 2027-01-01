"use client";

import { useState } from "react";
import Link from "next/link";
import { useTranslations } from "next-intl";
import { Alert, Box, Button, Card, Field, Flex, Input, Stack, Text } from "@chakra-ui/react";
import { authError } from "@/lib/authErrorMessage";

export default function ResetPasswordPage() {
  const t = useTranslations("auth.resetPassword");
  const tErrors = useTranslations("auth.errors");
  const token =
    typeof window !== "undefined"
      ? (new URLSearchParams(window.location.search).get("token") ?? "")
      : "";
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [done, setDone] = useState(false);

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault();
    setError("");
    if (newPassword !== confirmPassword) {
      setError(t("passwordMismatch"));
      return;
    }
    setLoading(true);
    try {
      const res = await fetch("/api/auth/reset-password", {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ token, newPassword }),
      });
      if (!res.ok) {
        const refusal = await authError(res, t("failed"), tErrors);
        setError(refusal.code === "INVALID_TOKEN" ? t("invalidLink") : refusal.message);
        return;
      }
      setDone(true);
    } catch {
      setError(t("failed"));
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
            {!token ? (
              <Stack gap="16px">
                <Alert.Root status="error" borderRadius="control">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Description fontSize="13px">{t("invalidLink")}</Alert.Description>
                  </Alert.Content>
                </Alert.Root>
                <Link href="/auth/forgot-password">
                  <Button w="100%" variant="outline" borderRadius="control">
                    {t("signIn")}
                  </Button>
                </Link>
              </Stack>
            ) : done ? (
              <Stack gap="16px">
                <Alert.Root status="success" borderRadius="control">
                  <Alert.Indicator />
                  <Alert.Content>
                    <Alert.Title fontSize="14px">{t("successTitle")}</Alert.Title>
                    <Alert.Description fontSize="13px">{t("successBody")}</Alert.Description>
                  </Alert.Content>
                </Alert.Root>
                <Link href="/auth/login?reset=1">
                  <Button w="100%" colorPalette="accent" borderRadius="control">
                    {t("signIn")}
                  </Button>
                </Link>
              </Stack>
            ) : (
              <form onSubmit={handleSubmit}>
                <Stack gap="16px">
                  <Field.Root required>
                    <Field.Label fontSize="13px" fontWeight="500">
                      {t("newPasswordLabel")}
                    </Field.Label>
                    <Input
                      type="password"
                      required
                      minLength={8}
                      value={newPassword}
                      onChange={(e) => setNewPassword(e.target.value)}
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
      </Box>
    </Flex>
  );
}
