import { readFile } from "node:fs/promises";
import { type Page, type Response, expect } from "@playwright/test";

export const WEB = process.env.PIXSHAR_TEST_WEB ?? "http://pixshar.localhost:8080";
export const API = process.env.PIXSHAR_TEST_API ?? "http://pixshar.localhost:8080";
export const ADMIN_EMAIL = process.env.PIXSHAR_TEST_ADMIN_EMAIL ?? "admin@example.com";
export const ADMIN_PASSWORD = process.env.PIXSHAR_TEST_ADMIN_PASSWORD ?? "changeme";
export function adminStatePath(): string {
  return process.env.PIXSHAR_TEST_BROWSER_STATE!;
}

// ─────────────────────────────────────────────────────────────────────────────
// Unique slug helper
// ─────────────────────────────────────────────────────────────────────────────

let counter = 0;
export function uniqueSlug(prefix = "e2e"): string {
  counter += 1;
  return `${prefix}-${Date.now()}-${counter}`;
}

// ─────────────────────────────────────────────────────────────────────────────
// Admin login
// ─────────────────────────────────────────────────────────────────────────────

/**
 * Navigates to the admin dashboard, relying on the pre-loaded storage state.
 * The playwright.config.ts sets storageState for all tests, so no sign-in form
 * is needed — we just navigate directly to /admin.
 */
export async function loginAsAdmin(page: Page): Promise<void> {
  await page.goto(`${WEB}/admin`);
  await expect(page).toHaveURL(/\/admin/, { timeout: 10_000 });
}

/**
 * Signs in through the login form UI (for tests that need to exercise the form).
 * Note: the login page uses unassociated <label> elements — target inputs by type.
 */
export async function loginViaForm(
  page: Page,
  email = ADMIN_EMAIL,
  password = ADMIN_PASSWORD,
): Promise<Response> {
  await page.goto(`${WEB}/auth/login`);
  await page.locator("input[type='email']").fill(email);
  await page.locator("input[type='password']").fill(password);
  const submit = async () => {
    const [response] = await Promise.all([
      page.waitForResponse(
        (result) =>
          result.url().endsWith("/api/auth/sign-in/email") && result.request().method() === "POST",
      ),
      page.getByRole("button", { name: /sign in/i }).click(),
    ]);
    return response;
  };
  const response = await submit();
  if (response.status() === 429) {
    const seconds = Number(response.headers()["x-retry-after"]);
    expect(seconds).toBeGreaterThan(0);
    expect(seconds).toBeLessThanOrEqual(10);
    await response.finished();
    await new Promise((resolve) => setTimeout(resolve, seconds * 1000 + 100));
    const retried = await submit();
    expect(retried.status()).not.toBe(429);
    return retried;
  }
  return response;
}

// ─────────────────────────────────────────────────────────────────────────────
// API helpers (for test fixture setup / teardown without going through the UI)
// ─────────────────────────────────────────────────────────────────────────────

export async function apiSignIn(): Promise<string> {
  const state = JSON.parse(await readFile(adminStatePath(), "utf8")) as {
    cookies: { name: string; value: string }[];
  };
  const cookie = state.cookies
    .filter(({ name }) => name.includes("better-auth.session"))
    .map(({ name, value }) => `${name}=${value}`)
    .join("; ");
  if (!cookie) throw new Error("Playwright setup did not save the admin session");
  return cookie;
}

export async function apiCreateEvent(
  cookie: string,
  opts: { name: string; slug: string; password: string },
): Promise<{ id: string; slug: string }> {
  const res = await fetch(`${API}/api/events`, {
    method: "POST",
    headers: { "Content-Type": "application/json", Cookie: cookie },
    body: JSON.stringify(opts),
  });
  if (!res.ok) throw new Error(`apiCreateEvent failed ${res.status}: ${await res.text()}`);
  return res.json();
}

export async function apiDeleteEvent(cookie: string, id: string): Promise<void> {
  await fetch(`${API}/api/events/${id}`, { method: "DELETE", headers: { Cookie: cookie } });
}
