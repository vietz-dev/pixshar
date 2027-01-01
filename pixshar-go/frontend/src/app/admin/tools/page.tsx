"use client";

import { useCallback, useEffect, useState } from "react";
import Link from "next/link";
import { useTranslations } from "next-intl";
import { Box, Button, Card, Heading, Progress, Text } from "@chakra-ui/react";

interface BackfillStatus {
  total: number;
  missing: number;
}

interface BackfillProgress {
  total: number;
  processed: number;
  done?: boolean;
}

/** Yields the JSON data of each server-sent event; EventSource cannot send the POST that starts the run. */
async function* eventData(body: ReadableStream<Uint8Array>): AsyncGenerator<BackfillProgress> {
  const reader = body.getReader();
  const decoder = new TextDecoder();
  let buffer = "";
  for (;;) {
    const { value, done } = await reader.read();
    if (done) return;
    buffer += decoder.decode(value, { stream: true });
    const events = buffer.split("\n\n");
    buffer = events.pop() ?? "";
    for (const event of events) {
      const data = event.split("\n").find((line) => line.startsWith("data:"));
      if (data) yield JSON.parse(data.slice("data:".length)) as BackfillProgress;
    }
  }
}

export default function AdminToolsPage() {
  const t = useTranslations("admin.tools");
  const tDetail = useTranslations("admin.eventDetail");
  const [status, setStatus] = useState<BackfillStatus | null>(null);
  const [progress, setProgress] = useState<BackfillProgress | null>(null);
  const [running, setRunning] = useState(false);
  const [error, setError] = useState("");

  const loadStatus = useCallback(async () => {
    try {
      const res = await fetch("/api/admin/backfill/status", { credentials: "include" });
      if (!res.ok) throw new Error(`Status refused with ${res.status}`);
      const next = (await res.json()) as BackfillStatus;
      setStatus(next);
      return next;
    } catch {
      setError(t("statusFailed"));
      return null;
    }
  }, [t]);

  useEffect(() => {
    void loadStatus();
  }, [loadStatus]);

  async function createPreviews() {
    setRunning(true);
    setError("");
    try {
      const res = await fetch("/api/admin/backfill/start", {
        method: "POST",
        credentials: "include",
      });
      if (res.status === 409) {
        setError(t("alreadyRunning"));
        return;
      }
      if (!res.ok || !res.body) throw new Error(`Start refused with ${res.status}`);
      let finished = false;
      for await (const next of eventData(res.body)) {
        setProgress(next);
        finished = !!next.done;
      }
      // The run skips photos it cannot read, and only the stored previews tell how many.
      const left = await loadStatus();
      if (!finished || (left && left.missing > 0)) setError(t("incomplete"));
    } catch {
      setError(t("incomplete"));
    } finally {
      setProgress(null);
      setRunning(false);
    }
  }

  return (
    <Box maxW="680px" mx="auto" px="24px" py="40px">
      <Link href="/admin">
        <Text as="span" color="fgMuted" fontSize="14px">
          ← {tDetail("backToEvents")}
        </Text>
      </Link>
      <Heading as="h1" m="12px 0 24px" fontSize="22px" fontWeight="600">
        {t("title")}
      </Heading>

      <Card.Root bg="surface" borderWidth="1px" borderColor="border" borderRadius="card">
        <Card.Body p="24px">
          <Heading as="h2" m="0 0 8px" fontSize="16px" fontWeight="600">
            {t("heading")}
          </Heading>
          <Text m="0 0 20px" color="fgMuted" fontSize="14px" lineHeight="1.6">
            {t("description")}
          </Text>

          {status && !progress && (
            <Text as="output" display="block" fontSize="14px">
              {status.missing === 0
                ? t("complete", { total: status.total })
                : t("missing", { missing: status.missing, total: status.total })}
            </Text>
          )}

          {progress && (
            <Progress.Root
              value={progress.processed}
              max={Math.max(progress.total, 1)}
              colorPalette="accent"
            >
              <Progress.Label fontSize="14px" fontWeight="400">
                {t("progress", { processed: progress.processed, total: progress.total })}
              </Progress.Label>
              <Progress.Track h="8px" borderRadius="pill" bg="border" mt="8px">
                <Progress.Range borderRadius="pill" transition="width .3s ease" />
              </Progress.Track>
            </Progress.Root>
          )}

          {error && (
            <Text role="alert" mt="12px" fontSize="14px" color="danger">
              {error}
            </Text>
          )}

          {(running || (status && status.missing > 0)) && (
            <Button
              onClick={createPreviews}
              disabled={running}
              colorPalette="accent"
              alignSelf="flex-start"
              mt="20px"
              borderRadius="control"
              fontSize="14px"
              fontWeight="500"
            >
              {running ? t("running") : t("start")}
            </Button>
          )}
        </Card.Body>
      </Card.Root>
    </Box>
  );
}
