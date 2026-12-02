/**
 * Playwright global setup: logs in once and saves browser storage state.
 * All tests that need an authenticated admin context load this state
 * instead of signing in each time, avoiding BetterAuth rate limits.
 */
import { chromium } from "@playwright/test";
import config from "../../playwright.config.js";
import { ADMIN_EMAIL, ADMIN_PASSWORD, ADMIN_STATE_PATH, WEB } from "./helpers.js";

export default async function globalSetup() {
  const browser = await chromium.launch(config.use?.launchOptions);
  const page = await browser.newPage();

  await page.goto(`${WEB}/auth/login`);
  await page.locator("input[type='email']").fill(ADMIN_EMAIL);
  await page.locator("input[type='password']").fill(ADMIN_PASSWORD);
  await page.getByRole("button", { name: /sign in/i }).click();
  await page.waitForURL(/\/admin/, { timeout: 15_000 });

  await page.context().storageState({ path: ADMIN_STATE_PATH });
  await browser.close();
}
