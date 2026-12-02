import { describe, it, expect } from "vitest";
import {
  API,
  ADMIN_EMAIL,
  ADMIN_PASSWORD,
  ORIGIN_HEADERS,
  authedFetch,
  signInAdmin,
} from "./helpers.js";

describe("Authentication", () => {
  describe("Given valid admin credentials", () => {
    describe("When signing in via POST /api/auth/sign-in/email", () => {
      it("Then it returns 200 with user data and a session cookie", async () => {
        const res = await fetch(`${API}/api/auth/sign-in/email`, {
          method: "POST",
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
        const res = await fetch(`${API}/api/auth/sign-in/email`, {
          method: "POST",
          headers: ORIGIN_HEADERS,
          body: JSON.stringify({ email: ADMIN_EMAIL, password: "wrong-password" }),
        });

        // BetterAuth rate-limits repeated failures; accept either 401 or 429 here.
        expect([401, 429]).toContain(res.status);
      });
    });

    describe("When signing in with an unknown email", () => {
      it("Then it returns 401 or 429 (rate-limited after prior failures)", async () => {
        const res = await fetch(`${API}/api/auth/sign-in/email`, {
          method: "POST",
          headers: ORIGIN_HEADERS,
          body: JSON.stringify({ email: "nobody@example.com", password: "any" }),
        });

        expect([401, 429]).toContain(res.status);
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
      expect(Object.keys(row).sort()).toEqual([
        "accountId",
        "createdAt",
        "id",
        "providerId",
        "scopes",
        "updatedAt",
        "userId",
      ]);
    }
  });

  it("expires a nonpersistent cookie's session after 24 hours and defaults to seven days", async () => {
    for (const [rememberMe, hours] of [
      [false, 24],
      [true, 168],
      [undefined, 168],
    ] as const) {
      const signed = await fetch(`${API}/api/auth/sign-in/email`, {
        method: "POST",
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
      } finally {
        await authedFetch("/api/auth/sign-out", cookie, { method: "POST" });
      }
    }
  });

  it("retains form login, safe callback metadata and disabled public entry points", async () => {
    const headers = { ...ORIGIN_HEADERS, "Content-Type": "application/x-www-form-urlencoded" };
    const login = await fetch(`${API}/api/auth/sign-in/email`, {
      method: "POST",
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
