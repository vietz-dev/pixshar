/* eslint-disable no-await-in-loop -- Requests share a live auth bucket and must be ordered. */
import { describe, it, expect } from "vitest";
import {
  API,
  ADMIN_EMAIL,
  ADMIN_PASSWORD,
  ORIGIN_HEADERS,
  authedFetch,
  signInAdmin,
} from "./helpers.js";

async function loginRequest(init: RequestInit): Promise<Response> {
  const request = () => fetch(`${API}/api/auth/sign-in/email`, { method: "POST", ...init });
  const result = await request();
  if (result.status !== 429) return result;
  const seconds = Number(result.headers.get("x-retry-after"));
  expect(seconds).toBeGreaterThan(0);
  expect(seconds).toBeLessThanOrEqual(10);
  await result.arrayBuffer();
  await new Promise((resolve) => setTimeout(resolve, seconds * 1000 + 100));
  return request();
}

function postAuth(path: string, cookie: string, data: object): Promise<Response> {
  return authedFetch(`/api/auth/${path}`, cookie, {
    method: "POST",
    body: JSON.stringify(data),
  });
}

describe("Authentication", () => {
  describe("Given valid admin credentials", () => {
    describe("When signing in via POST /api/auth/sign-in/email", () => {
      it("Then it returns 200 with user data and a session cookie", async () => {
        const res = await loginRequest({
          headers: ORIGIN_HEADERS,
          body: JSON.stringify({ email: ADMIN_EMAIL, password: ADMIN_PASSWORD }),
        });

        expect(res.status).toBe(200);

        const body = (await res.json()) as { user: { email: string } };
        expect(body.user.email).toBe(ADMIN_EMAIL);

        const cookies = res.headers.getSetCookie();
        const hasSessionCookie = cookies.some((c) =>
          /^(?:__Secure-)?better-auth\.session_token=/.test(c),
        );
        expect(hasSessionCookie).toBe(true);
      });
    });
  });

  describe("Given wrong credentials", () => {
    describe("When signing in with a bad password", () => {
      it("Then it returns 401", async () => {
        const res = await loginRequest({
          headers: ORIGIN_HEADERS,
          body: JSON.stringify({ email: ADMIN_EMAIL, password: "wrong-password" }),
        });

        expect(res.status).toBe(401);
        expect(await res.json()).toEqual({
          code: "INVALID_EMAIL_OR_PASSWORD",
          message: "Invalid email or password",
        });
      });
    });

    describe("When signing in with an unknown email", () => {
      it("Then it returns 401", async () => {
        const res = await loginRequest({
          headers: ORIGIN_HEADERS,
          body: JSON.stringify({ email: "nobody@example.com", password: "any" }),
        });

        expect(res.status).toBe(401);
        expect(await res.json()).toEqual({
          code: "INVALID_EMAIL_OR_PASSWORD",
          message: "Invalid email or password",
        });
      });
    });
  });

  describe("Given no session cookie", () => {
    describe("When requesting an admin-only route", () => {
      it("Then it returns 401 Unauthorized", async () => {
        const res = await fetch(`${API}/api/events`);
        expect(res.status).toBe(401);
      });
    });
  });
});

describe("Effective BetterAuth HTTP contracts", () => {
  it.each([["list-sessions"], ["list-accounts"]])(
    "requires a signed admin session for %s",
    async (path) => {
      const response = await fetch(`${API}/api/auth/${path}`);
      expect(response.status).toBe(401);
      expect(await response.json()).toEqual({ code: "UNAUTHORIZED", message: "Unauthorized" });
    },
  );

  it("lists the active session and strips private account fields", async () => {
    const cookie = await signInAdmin();
    const current = await authedFetch("/api/auth/get-session?disableRefresh=true", cookie);
    expect(current.status).toBe(200);
    const { session, user } = (await current.json()) as {
      session: { id: string };
      user: { id: string };
    };
    const listed = await authedFetch("/api/auth/list-sessions", cookie);
    expect(listed.status).toBe(200);
    expect(listed.headers.get("cache-control")).toBe("private, no-store");
    expect(await listed.json()).toEqual(
      expect.arrayContaining([expect.objectContaining({ id: session.id, userId: user.id })]),
    );

    const accounts = await authedFetch("/api/auth/list-accounts", cookie);
    expect(accounts.status).toBe(200);
    expect(accounts.headers.get("cache-control")).toBe("private, no-store");
    const rows = (await accounts.json()) as Record<string, unknown>[];
    expect(rows).toEqual(
      expect.arrayContaining([
        expect.objectContaining({ providerId: "credential", userId: user.id, scopes: [] }),
      ]),
    );
    for (const row of rows) {
      expect(new Set(Object.keys(row))).toEqual(
        new Set(["accountId", "createdAt", "id", "providerId", "scopes", "updatedAt", "userId"]),
      );
    }
  });

  it("expires a nonpersistent cookie's session after 24 hours and defaults to seven days", async () => {
    for (const [rememberMe, hours] of [
      [false, 24],
      [true, 168],
      [undefined, 168],
    ] as const) {
      const signed = await loginRequest({
        headers: ORIGIN_HEADERS,
        body: JSON.stringify({ email: ADMIN_EMAIL, password: ADMIN_PASSWORD, rememberMe }),
      });
      expect(signed.status).toBe(200);
      const cookies = signed.headers.getSetCookie();
      const sessionCookie = cookies.find((header) => header.includes("better-auth.session_token="));
      expect(sessionCookie).toBeDefined();
      expect(sessionCookie!.includes("Max-Age=604800")).toBe(hours === 168);
      if (hours === 24) expect(sessionCookie).not.toMatch(/Expires=|Max-Age=/i);
      const cookie = cookies.map((header) => header.split(";")[0]).join("; ");
      try {
        const response = await authedFetch("/api/auth/get-session?disableRefresh=true", cookie);
        expect(response.status).toBe(200);
        const { session } = (await response.json()) as {
          session: { expiresAt: string; createdAt: string };
        };
        expect(Date.parse(session.expiresAt) - Date.parse(session.createdAt)).toBe(
          hours * 3_600_000,
        );
        const tokenOnly = sessionCookie!.split(";")[0];
        const prefix = tokenOnly.split("=")[0].replace(/session_token$/, "");
        const profile = await postAuth(
          "update-user",
          `${tokenOnly}; ${prefix}session_data.0=fixture-stale`,
          { name: "Fixture Operator" },
        );
        expect(profile.status).toBe(200);
        expect(await profile.json()).toEqual({ status: true });
        const refreshed = profile.headers.getSetCookie();
        const refreshedToken = refreshed.find((line) => line.startsWith(`${prefix}session_token=`));
        expect(refreshedToken?.split(";")[0]).toBe(tokenOnly);
        expect(refreshedToken).toMatch(/Path=\//);
        expect(refreshedToken).toMatch(/HttpOnly/);
        expect(refreshedToken).toMatch(/SameSite=Lax/);
        if (hours === 24) {
          expect(refreshedToken).not.toMatch(/Expires=|Max-Age=/i);
          expect(refreshed.some((line) => line.startsWith(`${prefix}dont_remember=`))).toBe(true);
        } else {
          expect(refreshedToken).toContain("Max-Age=604800");
        }
        for (const name of ["session_data", "session_data.0"]) {
          const stale = refreshed.find((line) => line.startsWith(`${prefix}${name}=`));
          expect(stale).toContain(`${prefix}${name}=;`);
          expect(stale).toContain("Max-Age=0");
        }
        const updated = await authedFetch("/api/auth/get-session?disableRefresh=true", tokenOnly);
        expect(await updated.json()).toMatchObject({
          session: { expiresAt: session.expiresAt },
          user: { name: "Fixture Operator" },
        });
      } finally {
        await authedFetch("/api/auth/sign-out", cookie, { method: "POST" });
      }
    }
  });

  it("limits each password endpoint independently and reports field and type failures", async () => {
    const cookie = await signInAdmin();
    for (let attempt = 0; attempt < 11; attempt++) {
      const verify = await postAuth("verify-password", cookie, { password: ADMIN_PASSWORD });
      expect(verify.status).toBe(200);
      expect(await verify.json()).toEqual({ status: true });
    }
    const change = {
      currentPassword: ADMIN_PASSWORD,
      newPassword: "unused-fixture-secret",
    };
    // Omit credential values from failures and avoid changing the shared fixture password.
    const missing = await postAuth("change-password", cookie, { newPassword: change.newPassword });
    expect(missing.status).toBe(400);
    expect(await missing.json()).toEqual({
      code: "VALIDATION_ERROR",
      message: "[body.currentPassword] Invalid input: expected string, received undefined",
    });
    const revoke = await postAuth("revoke-session", cookie, { token: 7 });
    expect(revoke.status).toBe(400);
    expect(await revoke.json()).toEqual({
      code: "VALIDATION_ERROR",
      message: "[body.token] Invalid input: expected string, received number",
    });
    const invalid = { ...change, currentPassword: "incorrect-fixture-secret" };
    for (let attempt = 0; attempt < 2; attempt++) {
      const response = await postAuth("change-password", cookie, invalid);
      expect(response.status).toBe(400);
      expect(await response.json()).toMatchObject({ code: "INVALID_PASSWORD" });
    }
    const denied = await postAuth("change-password?source=sdk", cookie, invalid);
    expect(denied.status).toBe(429);
    expect(denied.headers.get("content-type")).toBe("application/octet-stream");
    expect(denied.headers.get("retry-after")).toBeNull();
    expect(await denied.text()).toBe('{"message":"Too many requests. Please try again later."}');
    const remaining = Number(denied.headers.get("x-retry-after"));
    expect(remaining).toBeGreaterThan(0);
    expect(remaining).toBeLessThanOrEqual(10);
    const verify = await postAuth("verify-password", cookie, { password: ADMIN_PASSWORD });
    expect(verify.status).toBe(200);
    await new Promise((resolve) => setTimeout(resolve, remaining * 1000 + 100));
    const after = await postAuth("change-password", cookie, invalid);
    expect(after.status).toBe(400);
    expect(await after.json()).toMatchObject({ code: "INVALID_PASSWORD" });
  });

  it("rejects form payloads for both JSON-only password operations", async () => {
    const cookie = await signInAdmin();
    const mediaType = "application/x-www-form-urlencoded";
    // This request also consumes a slot, so keep it after the explicit rate regression.
    for (const [path, fields] of [
      ["verify-password", { password: ADMIN_PASSWORD }],
      [
        "change-password",
        { currentPassword: ADMIN_PASSWORD, newPassword: "unused-fixture-secret" },
      ],
    ] as const) {
      const result = await authedFetch(`/api/auth/${path}`, cookie, {
        method: "POST",
        headers: { "Content-Type": mediaType },
        body: new URLSearchParams(Object.entries(fields)),
      });
      expect(result.status).toBe(415);
      expect(await result.json()).toEqual({
        code: "UNSUPPORTED_MEDIA_TYPE",
        message: `Content-Type "${mediaType}" is not allowed. Allowed types: application/json`,
      });
    }
  });

  it("retains form login, safe callback metadata and disabled public entry points", async () => {
    const headers = { ...ORIGIN_HEADERS, "Content-Type": "application/x-www-form-urlencoded" };
    const login = await loginRequest({
      headers,
      redirect: "manual",
      body: new URLSearchParams({
        email: ADMIN_EMAIL,
        password: ADMIN_PASSWORD,
        callbackURL: "/admin",
      }),
    });
    expect(login.status).toBe(200);
    expect(login.headers.get("location")).toBe("/admin");
    expect(await login.json()).toMatchObject({ redirect: true, url: "/admin" });
    const cookie = login.headers
      .getSetCookie()
      .map((line) => line.split(";")[0])
      .join("; ");
    await authedFetch("/api/auth/sign-out", cookie, { method: "POST" });

    const operations = [
      {
        path: "sign-up/email",
        code: "EMAIL_PASSWORD_SIGN_UP_DISABLED",
        status: 400,
        data: { name: "Guest", email: "signup@example.invalid", password: "fixture-password" },
      },
      {
        path: "request-password-reset",
        code: "RESET_PASSWORD_DISABLED",
        status: 400,
        data: { email: ADMIN_EMAIL },
      },
      {
        path: "sign-in/social",
        code: "PROVIDER_NOT_FOUND",
        status: 404,
        data: { provider: "google" },
      },
      {
        path: "send-verification-email",
        code: "VERIFICATION_EMAIL_NOT_ENABLED",
        status: 400,
        data: { email: ADMIN_EMAIL },
      },
      {
        path: "get-session",
        code: "METHOD_NOT_ALLOWED_DEFER_SESSION_REQUIRED",
        status: 405,
        data: {},
      },
    ];
    await Promise.all(
      operations.map(async ({ path, code, status, data }) => {
        const result = await fetch(`${API}/api/auth/${path}`, {
          method: "POST",
          headers: ORIGIN_HEADERS,
          body: JSON.stringify(data),
        });
        expect(result.status).toBe(status);
        expect(await result.json()).toMatchObject({ code });
      }),
    );
  });
});
