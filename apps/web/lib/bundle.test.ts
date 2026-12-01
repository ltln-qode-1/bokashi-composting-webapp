import { beforeEach, describe, expect, it, vi } from "vitest";
import { BUNDLE_STORAGE_KEY, loadBundle, type ConfigBundle } from "./bundle";

const stored: ConfigBundle = { version: 3, schemaVersion: 1, minClientVersion: "1.0.0", content: { tutorials: ["setup_1"] } };
const defaults = { tutorials: ["default"] };

function respond(status: number, body?: unknown, etag?: string) {
  return {
    status,
    ok: status >= 200 && status < 300,
    headers: new Headers(etag ? { ETag: etag } : {}),
    json: async () => body,
  };
}

function seedCache() {
  window.localStorage.setItem(BUNDLE_STORAGE_KEY, JSON.stringify({ etag: '"abc"', bundle: stored }));
}

beforeEach(() => {
  window.localStorage.clear();
});

describe("loadBundle", () => {
  const cases: {
    name: string;
    cached: boolean;
    fetch: () => Promise<unknown>;
    source: string;
    upgrade: boolean;
    shown: unknown;
  }[] = [
    { name: "network off with a cache shows the last activated bundle", cached: true, fetch: () => Promise.reject(new TypeError("offline")), source: "cache", upgrade: false, shown: stored },
    { name: "network off with no cache shows the in-app defaults", cached: false, fetch: () => Promise.reject(new TypeError("offline")), source: "defaults", upgrade: false, shown: defaults },
    { name: "304 keeps the cached bundle", cached: true, fetch: async () => respond(304), source: "cache", upgrade: false, shown: stored },
    { name: "426 keeps the cached bundle and flags the upgrade", cached: true, fetch: async () => respond(426, { error: "client_too_old" }), source: "cache", upgrade: true, shown: stored },
    { name: "426 with no cache falls to the defaults", cached: false, fetch: async () => respond(426, { error: "client_too_old" }), source: "defaults", upgrade: true, shown: defaults },
    { name: "429 keeps the cached bundle", cached: true, fetch: async () => respond(429), source: "cache", upgrade: false, shown: stored },
    { name: "503 keeps the cached bundle", cached: true, fetch: async () => respond(503), source: "cache", upgrade: false, shown: stored },
    { name: "200 shows the fresh bundle", cached: true, fetch: async () => respond(200, { ...stored, version: 4 }, '"def"'), source: "network", upgrade: false, shown: { ...stored, version: 4 } },
  ];

  for (const c of cases) {
    it(c.name, async () => {
      if (c.cached) seedCache();
      vi.stubGlobal("fetch", vi.fn(c.fetch));
      const r = await loadBundle("1.0.0", defaults);
      expect(r.source).toBe(c.source);
      expect(r.upgradeRequired).toBe(c.upgrade);
      expect(r.bundle).toEqual(c.shown);
    });
  }

  it("sends the client version and the stored ETag", async () => {
    seedCache();
    const fetchMock = vi.fn(async () => respond(304));
    vi.stubGlobal("fetch", fetchMock);
    await loadBundle("1.2.3", defaults);
    const init = (fetchMock.mock.calls[0] as unknown as [string, RequestInit])[1];
    expect(init.headers).toMatchObject({ "X-Client-Version": "1.2.3", "If-None-Match": '"abc"' });
  });

  it("stores a 200 so a later offline load still shows it", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, stored, '"abc"')));
    await loadBundle("1.0.0", defaults);
    vi.stubGlobal("fetch", vi.fn(() => Promise.reject(new TypeError("offline"))));
    const r = await loadBundle("1.0.0", defaults);
    expect(r).toMatchObject({ source: "cache", bundle: stored });
  });
});
