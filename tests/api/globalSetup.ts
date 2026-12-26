import { rmSync, writeFileSync } from "node:fs";
import { ADMIN_COOKIE_PATH, ADMIN_EMAIL, ADMIN_PASSWORD, API, ORIGIN_HEADERS } from "./helpers.js";

export async function setup() {
  const res = await fetch(`${API}/api/auth/sign-in/email`, {
    method: "POST",
    headers: ORIGIN_HEADERS,
    body: JSON.stringify({ email: ADMIN_EMAIL, password: ADMIN_PASSWORD }),
  });
  if (!res.ok) {
    throw new Error(`Global setup: admin sign-in failed with ${res.status}: ${await res.text()}`);
  }
  const cookies = res.headers
    .getSetCookie()
    .map((cookie) => cookie.split(";")[0])
    .join("; ");
  if (!cookies) throw new Error("Global setup: admin sign-in returned no session cookie");
  writeFileSync(ADMIN_COOKIE_PATH, cookies, { mode: 0o600 });
  return () => rmSync(ADMIN_COOKIE_PATH, { force: true });
}
