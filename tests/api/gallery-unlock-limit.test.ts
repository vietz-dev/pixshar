import { describe, expect, it } from "vitest";
import { API, createEvent, deleteEvent, signInAdmin } from "./helpers.js";

const password = "summer-wedding";

async function unlock(slug: string, guess: string): Promise<number> {
  const response = await fetch(`${API}/api/gallery/${slug}/unlock`, {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ password: guess }),
  });
  await response.arrayBuffer();
  return response.status;
}

describe("Gallery unlocks from one shared address", () => {
  it("does not charge successful unlocks against the five-guess allowance", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { name: "Summer wedding", password });
    try {
      const correct = [];
      for (let guest = 0; guest < 8; guest++) correct.push(await unlock(event.slug, password));
      expect(correct).toEqual(Array(8).fill(200));

      const wrong = [];
      for (let guess = 0; guess < 6; guess++) {
        if (guess === 4) expect(await unlock(event.slug, password)).toBe(200);
        wrong.push(await unlock(event.slug, `guess-${guess}`));
      }
      expect(wrong).toEqual([401, 401, 401, 401, 401, 429]);
    } finally {
      await deleteEvent(admin, event.id);
    }
  });

  // The password form tells the guest how long to wait.
  it("tells a guest refused after five wrong passwords when to try again", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { name: "Garden party", password });
    try {
      for (let guess = 0; guess < 5; guess++) await unlock(event.slug, `guess-${guess}`);
      const refused = await fetch(`${API}/api/gallery/${event.slug}/unlock`, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ password }),
      });
      expect(refused.status).toBe(429);
      const seconds = Number(refused.headers.get("Retry-After"));
      expect(seconds).toBeGreaterThanOrEqual(1);
      expect(seconds).toBeLessThanOrEqual(60);
    } finally {
      await deleteEvent(admin, event.id);
    }
  });

  it("admits a burst of correct passwords but does not let simultaneous wrong guesses exceed five", async () => {
    const admin = await signInAdmin();
    const event = await createEvent(admin, { name: "Wedding reception", password });
    try {
      const correct = await Promise.all(
        Array.from({ length: 8 }, () => unlock(event.slug, password)),
      );
      expect(correct).toEqual(Array(8).fill(200));

      const wrong = await Promise.all(
        Array.from({ length: 8 }, (_, guess) => unlock(event.slug, `guess-${guess}`)),
      );
      expect(wrong.sort()).toEqual([401, 401, 401, 401, 401, 429, 429, 429]);
    } finally {
      await deleteEvent(admin, event.id);
    }
  });
});
