import { useCallback, useEffect, useRef, useState } from "react";

// Long enough to ride out the browser filling its send buffer, short enough to follow the line.
const WINDOW_MS = 15_000;
const SETTLE_MS = 3_000;

/** Measures sent bytes per second; null until there is enough to go by. */
export function useTransferSpeed(sending: boolean) {
  const sent = useRef<{ at: number; bytes: number }[]>([]);
  const [bytesPerSecond, setBytesPerSecond] = useState<number | null>(null);

  useEffect(() => {
    if (!sending) return;
    sent.current = [];
    let startedAt: number | undefined;
    // A timer, not the transfer's own events, so a stalled line is seen to slow down.
    const timer = setInterval(() => {
      const now = performance.now();
      startedAt ??= sent.current[0]?.at;
      if (startedAt === undefined || now - startedAt < SETTLE_MS) return;
      const since = Math.max(startedAt, now - WINDOW_MS);
      sent.current = sent.current.filter(({ at }) => at >= since);
      const bytes = sent.current.reduce((sum, sample) => sum + sample.bytes, 0);
      setBytesPerSecond((bytes * 1_000) / (now - since));
    }, 1_000);
    return () => {
      clearInterval(timer);
      setBytesPerSecond(null);
    };
  }, [sending]);

  const onSent = useCallback((bytes: number) => {
    sent.current.push({ at: performance.now(), bytes });
  }, []);

  return { bytesPerSecond, onSent };
}
