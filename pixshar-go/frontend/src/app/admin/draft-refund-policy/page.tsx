"use client";

import { useEffect, useState } from "react";
import { useTranslations } from "next-intl";
import { Alert, Box, Heading, Link, List, Text } from "@chakra-ui/react";

export default function DraftRefundPolicyPage() {
  const t = useTranslations("draftPolicy");
  const common = useTranslations("common");
  const [policy, setPolicy] = useState<string | null>(null);
  const [unavailable, setUnavailable] = useState(false);

  useEffect(() => {
    const controller = new AbortController();
    fetch("/api/admin/draft-refund-policy", { credentials: "include", signal: controller.signal })
      .then(async (response) => {
        if (!response.ok) throw new Error("Draft unavailable");
        return (await response.json()) as { policy: string };
      })
      .then((result) => setPolicy(result.policy))
      .catch(() => {
        if (!controller.signal.aborted) setUnavailable(true);
      });
    return () => controller.abort();
  }, []);

  return (
    <Box minH="100vh" bg="bg" px={{ base: "16px", md: "32px" }} py="32px">
      <Box maxW="860px" mx="auto">
        <Link
          href="/admin"
          color="fgMuted"
          display="inline-flex"
          alignItems="center"
          gap="6px"
          fontSize="13.5px"
          _hover={{ color: "fg" }}
        >
          <svg
            width="15"
            height="15"
            viewBox="0 0 24 24"
            fill="none"
            stroke="currentColor"
            strokeWidth="2"
            aria-hidden="true"
          >
            <path d="m15 18-6-6 6-6" />
          </svg>
          {t("back")}
        </Link>
        {unavailable && (
          <Text role="alert" mt="24px">
            {t("unavailable")}
          </Text>
        )}
        {!policy && !unavailable && <Text mt="24px">{common("loading")}</Text>}
        {policy
          ?.trim()
          .split(/\n\s*\n/)
          .map((block) => {
            if (block.startsWith("# ")) {
              return (
                <Heading key={block} as="h1" size="2xl" mt="24px" mb="20px">
                  {block.slice(2)}
                </Heading>
              );
            }
            if (block.startsWith("> ")) {
              return (
                <Alert.Root key={block} status="warning" role="alert" mb="24px" borderRadius="card">
                  <Alert.Indicator />
                  <Alert.Description>{block.slice(2)}</Alert.Description>
                </Alert.Root>
              );
            }
            if (block.startsWith("## ")) {
              return (
                <Heading key={block} as="h2" size="lg" mt="28px" mb="12px">
                  {block.slice(3)}
                </Heading>
              );
            }
            if (block.startsWith("- ")) {
              return (
                <List.Root key={block} pl="20px" gap="8px">
                  {block.split("\n").map((item) => (
                    <List.Item key={item}>{item.slice(2)}</List.Item>
                  ))}
                </List.Root>
              );
            }
            return (
              <Text key={block} mb="16px">
                {block}
              </Text>
            );
          })}
      </Box>
    </Box>
  );
}
