import { defineConfig, devices } from "@playwright/test";
import { ADMIN_STATE_PATH, WEB } from "./tests/e2e/helpers.js";

export default defineConfig({
  testDir: "./tests/e2e",
  timeout: 30_000,
  retries: process.env.CI ? 2 : 0,
  workers: 1, // serial — tests share a live DB and auth state
  reporter: [["list"], ["html", { open: "never", outputFolder: "tests/e2e/report" }]],
  globalSetup: "./tests/e2e/global-setup.ts",

  use: {
    baseURL: WEB,
    launchOptions: {
      args: [
        "--host-resolver-rules=MAP fonts.googleapis.com ~NOTFOUND, MAP fonts.gstatic.com ~NOTFOUND",
      ],
    },
    headless: true,
    screenshot: "only-on-failure",
    video: "retain-on-failure",
    // All tests start pre-authenticated as admin.
    // Tests that need a guest context call page.context().clearCookies().
    storageState: ADMIN_STATE_PATH,
  },

  projects: [
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"] },
    },
  ],

  webServer: undefined,
});
