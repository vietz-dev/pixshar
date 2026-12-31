import { defineConfig, devices } from "@playwright/test";
import { adminStatePath, WEB } from "./tests/e2e/helpers.js";

import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";

const run = (process.env.PIXSHAR_TEST_BROWSER_RUN ??= mkdtempSync(
  join(tmpdir(), "pixshar-browser-"),
));
process.env.PIXSHAR_TEST_BROWSER_STATE ??= join(run, "admin.json");

export default defineConfig({
  outputDir: join(run, "results"),
  testDir: "./tests/e2e",
  timeout: 30_000,
  retries: 0,
  workers: 1, // serial — tests share a live DB and auth state
  reporter: [["list"], ["html", { open: "never", outputFolder: join(run, "report") }]],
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
    // No video: the trace already keeps a filmstrip of a failure. Recording adds over 40% to a
    // test's CPU time, and finishing the file can outlast the clean-up limit on a busy machine.
    trace: "retain-on-failure",
    // All tests start pre-authenticated as admin.
    // Tests that need a guest context call page.context().clearCookies().
    storageState: adminStatePath(),
  },

  projects: [
    {
      name: "chromium",
      use: { ...devices["Desktop Chrome"] },
    },
  ],

  webServer: undefined,
});
