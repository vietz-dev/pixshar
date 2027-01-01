import { useEffect, useEffectEvent } from "react";
import { retryAfterSeconds } from "./retryAfter";

export type LoadRetry = { afterMs: number } | null;

/** When to load a page again that the server refused because too many people behind one address opened it. */
export function loadRetry(refusal: Response): LoadRetry {
  // Everyone refused in the same minute gets the same Retry-After; spread them out when they come back.
  return { afterMs: retryAfterSeconds(refusal) * 1_000 + Math.random() * 5_000 };
}

export function useLoadRetry(retry: LoadRetry, load: () => void) {
  const onDue = useEffectEvent(load);
  useEffect(() => {
    if (!retry) return;
    const timer = window.setTimeout(onDue, retry.afterMs);
    return () => window.clearTimeout(timer);
  }, [retry]);
}
