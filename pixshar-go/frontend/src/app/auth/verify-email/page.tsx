"use client";

import { useEffect, useState } from "react";
import Link from "next/link";
import { useTranslations } from "next-intl";
import { Alert, Box, Button, Card, Flex, Spinner, Stack, Text } from "@chakra-ui/react";

export default function VerifyEmailPage() {
  const t = useTranslations("auth.verifyEmail");
  const token =
    typeof window !== "undefined"
      ? (new URLSearchParams(window.location.search).get("token") ?? "")
      : "";
  const [status, setStatus] = useState<"loading" | "success" | "error">(
    token ? "loading" : "error",
  );
  const [message, setMessage] = useState(token ? "" : t("failedBody"));

  useEffect(() => {
    if (!token) return;
    fetch("/api/auth/verify-email", {
      method: "POST",
      headers: { "Content-Type": "application/json" },
      body: JSON.stringify({ token }),
    })
      .then(async (res) => {
        if (!res.ok) {
          const data = (await res.json().catch(() => ({}))) as { message?: string };
          throw new Error(data.message || t("failedBody"));
        }
        setStatus("success");
        return true;
      })
      .catch((err) => {
        setStatus("error");
        setMessage(err instanceof Error ? err.message : t("failedBody"));
      });
  }, [token, t]);

  return (
    <Flex minH="100vh" align="center" justify="center" px="20px" py="40px" bgImage="authCover">
      <Box w="100%" maxW="400px" animation="pxRise .5s ease both">
        <Card.Root bg="surface" borderColor="border" borderRadius="card">
          <Card.Body px="24px" py="28px">
            {status === "loading" && (
              <Stack align="center" gap="12px" py="12px">
                <Spinner color="accent" />
                <Text fontSize="14px" color="fgMuted">
                  {t("verifying")}
                </Text>
              </Stack>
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
