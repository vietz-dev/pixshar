import { afterAll, beforeAll, describe, expect, it } from "vitest";
import {
  API,
  authedFetch,
  createEvent,
  deleteEvent,
  signInAdmin,
  type TestEvent,
} from "./helpers.js";

describe("Approved album offers", () => {
  it("publishes the four versioned, gross EUR offers", async () => {
    const response = await fetch(`${API}/api/album-offers`);
    expect(response.status).toBe(200);
    expect(await response.json()).toEqual([
      {
        id: "5gb-90d",
        version: 1,
        currency: "EUR",
        grossCents: 2400,
        originalBytes: 5000000000,
        termDays: 90,
      },
      {
        id: "5gb-365d",
        version: 1,
        currency: "EUR",
        grossCents: 3900,
        originalBytes: 5000000000,
        termDays: 365,
      },
      {
        id: "25gb-90d",
        version: 1,
        currency: "EUR",
        grossCents: 4400,
        originalBytes: 25000000000,
        termDays: 90,
      },
      {
        id: "25gb-365d",
        version: 1,
        currency: "EUR",
        grossCents: 7900,
        originalBytes: 25000000000,
        termDays: 365,
      },
    ]);
  });
});

describe.skipIf(process.env.PIXSHAR_HOSTED_MODE !== "true")(
  "Approved hosted album purchase",
  () => {
    let cookie: string;
    let album: TestEvent;

    beforeAll(async () => {
      cookie = await signInAdmin();
      album = await createEvent(cookie, { name: "Wedding album" });
    });

    afterAll(async () => {
      if (album) await deleteEvent(cookie, album.id);
    });

    it("snapshots server terms without activating and handles retries", async () => {
      const path = `/api/events/${album.id}/purchase`;
      const request = () =>
        authedFetch(path, cookie, {
          method: "POST",
          body: JSON.stringify({
            offerId: "5gb-90d",
            version: 1,
            grossCents: 1,
            originalBytes: 99999999999,
          }),
        });
      expect((await fetch(`${API}${path}`, { method: "POST" })).status).toBe(401);
      const created = await request();
      expect(created.status).toBe(201);
      const { id } = (await created.json()) as { id: string };
      const retried = await request();
      expect(retried.status).toBe(201);
      expect(await retried.json()).toEqual({ id });
      const entitlement = await authedFetch(`/api/events/${album.id}/entitlement`, cookie);
      expect(entitlement.status).toBe(200);
      expect(await entitlement.json()).toEqual({
        id,
        offerId: "5gb-90d",
        version: 1,
        currency: "EUR",
        grossCents: 2400,
        originalBytes: 5000000000,
        termDays: 90,
        paidAt: null,
        expiresAt: null,
      });
      const conflict = await authedFetch(path, cookie, {
        method: "POST",
        body: JSON.stringify({ offerId: "25gb-365d", version: 1 }),
      });
      expect(conflict.status).toBe(409);
    });
  },
);
