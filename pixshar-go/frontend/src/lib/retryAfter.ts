const DEFAULT_RETRY_AFTER_SECONDS = 60;

/** Seconds a 429 response asks to wait; sign-in routes name the header X-Retry-After. */
export function retryAfterSeconds(response: Response): number {
  const header = response.headers.get("Retry-After") ?? response.headers.get("X-Retry-After");
  return Number(header) || DEFAULT_RETRY_AFTER_SECONDS;
}
