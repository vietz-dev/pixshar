import { execFileSync } from "node:child_process";
import { createHmac, randomUUID } from "node:crypto";
import { test, expect } from "@playwright/test";
import { WEB } from "./helpers.js";

test("Requested refund policy is a clearly marked private draft", async ({ page, browser }) => {
  const guest = await browser.newContext({ storageState: { cookies: [], origins: [] } });
  try {
    const response = await guest.request.get(`${WEB}/api/admin/draft-refund-policy`);
    expect(response.status()).toBe(401);
  } finally {
    await guest.close();
  }
  if (process.env.PIXSHAR_HOSTED_MODE === "true") {
    const project = process.env.PIXSHAR_CI_PROJECT;
    if (
      !project ||
      !/^[a-z0-9_-]+$/.test(project) ||
      process.env.BETTER_AUTH_SECRET !== "disposable-ci-secret-at-least-thirty-two-bytes"
    ) {
      throw new Error("A disposable hosted fixture is required");
    }
    const id = randomUUID().replaceAll("-", "");
    const token = randomUUID().replaceAll("-", "");
    const sql = (statement: string) =>
      execFileSync("docker", [
        "compose",
        "-p",
        project,
        "-f",
        "tests/ci-compose.yml",
        "exec",
        "-T",
        "postgres",
        "psql",
        "-U",
        "pixshar",
        "-d",
        "pixshar_app_check",
        "-X",
        "-q",
        "-v",
        "ON_ERROR_STOP=1",
        "-c",
        statement,
      ]);
    sql(`INSERT INTO "user"(id,email,"emailVerified",native_role,"updatedAt") VALUES('${id}','${id}@example.invalid',true,'OWNER',now());
      INSERT INTO session(id,"userId",token,"expiresAt","updatedAt") VALUES('session${id}','${id}','${token}',now()+interval '1 day',now())`);
    const owner = await browser.newContext({ storageState: { cookies: [], origins: [] } });
    try {
      const mac = createHmac("sha256", process.env.BETTER_AUTH_SECRET)
        .update(token)
        .digest("base64");
      await owner.addCookies([
        { name: "better-auth.session_token", value: `${token}.${mac}`, url: WEB },
      ]);
      const response = await owner.request.get(`${WEB}/api/admin/draft-refund-policy`);
      expect(response.status()).toBe(403);
    } finally {
      await owner.close();
      sql(`DELETE FROM session WHERE "userId"='${id}'; DELETE FROM "user" WHERE id='${id}'`);
    }
  }
  const check = async (viewport: { width: number; height: number }) => {
    await page.setViewportSize(viewport);
    await page.goto(`${WEB}/admin/draft-refund-policy`);
    await expect(
      page.getByRole("heading", { name: "Draft cancellation and refund policy — placeholder" }),
    ).toBeVisible();
    await expect(
      page.getByRole("alert").filter({ hasText: "NOT APPROVED — NOT FINAL — NOT FOR PUBLICATION" }),
    ).toBeVisible();
    await expect(
      page.getByRole("heading", { name: "Decisions required before publication" }),
    ).toBeVisible();
    await expect(page.getByText(/Obtain German legal review/)).toBeVisible();
  };
  await check({ width: 1280, height: 800 });
  await check({ width: 375, height: 812 });
});
