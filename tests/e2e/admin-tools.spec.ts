import { once } from "node:events";
import { createServer, type ServerResponse } from "node:http";
import type { AddressInfo } from "node:net";
import { expect, test } from "@playwright/test";
import { WEB } from "./helpers.js";

// Recorded from a run over an album of 33 photos without previews.
const run = {
  started: 'event: message\ndata: {"processed":0,"total":33}\n\n',
  partly: 'event: message\ndata: {"processed":20,"total":33}\n\n',
  finished:
    'event: message\ndata: {"processed":33,"total":33}\n\nevent: message\ndata: {"done":true,"processed":33,"total":33}\n\n',
};

// The Tools page never showed progress, because it did not understand the server's events.
test("The Tools page shows how many previews are done while the server creates them", async ({
  page,
}) => {
  const responses: ServerResponse[] = [];
  const server = createServer((_, response) => {
    response.writeHead(200, { "Content-Type": "text/event-stream" });
    response.write(run.started);
    responses.push(response);
  }).listen(0, "127.0.0.1");
  await once(server, "listening");
  const { port } = server.address() as AddressInfo;
  let missing = 33;
  try {
    await page.route("**/api/admin/backfill/status", (route) =>
      route.fulfill({ json: { missing, total: 33 } }),
    );
    // A real server, since a fulfilled route can only send the whole run at once.
    await page.route("**/api/admin/backfill/start", (route) =>
      route.continue({ url: `http://127.0.0.1:${port}/` }),
    );
    await page.goto(`${WEB}/admin/tools`);
    await expect(page.getByText("33 of 33 photos without a preview.")).toBeVisible();
    await page.getByRole("button", { name: "Create previews" }).click();
    await expect(page.getByText("0 of 33 photos processed")).toBeVisible();

    responses[0].write(run.partly);
    await expect(page.getByText("20 of 33 photos processed")).toBeVisible();

    missing = 0;
    responses[0].end(run.finished);
    await expect(page.getByText("All 33 photos have their preview.")).toBeVisible();
    await expect(page.getByRole("button", { name: "Create previews" })).toBeHidden();
  } finally {
    for (const response of responses) response.destroy();
    server.close();
  }
});
