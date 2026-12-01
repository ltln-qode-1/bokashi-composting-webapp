import { beforeEach, describe, expect, it, vi } from "vitest";
import { BUNDLE_STORAGE_KEY, isValidBundle, loadBundle, shouldActivate, type ConfigBundle } from "./bundle";

const active: ConfigBundle = { version: 5, schemaVersion: 1, minClientVersion: "1.0.0", content: { tutorials: ["active"] } };
const defaults = { tutorials: ["default"] };

const newer = (): ConfigBundle => ({ ...active, version: 6, content: { tutorials: ["newer"] } });

function respond(status: number, body?: unknown, etag = '"next"') {
  return {
    status,
    ok: status >= 200 && status < 300,
    headers: new Headers({ ETag: etag }),
    json: async () => {
      if (body === undefined) throw new SyntaxError("Unexpected end of JSON input");
      return body;
    },
  };
}

function seedCache() {
  window.localStorage.setItem(BUNDLE_STORAGE_KEY, JSON.stringify({ etag: '"active"', bundle: active }));
}

function storedBundle() {
  const raw = window.localStorage.getItem(BUNDLE_STORAGE_KEY);
  return raw ? (JSON.parse(raw) as { etag: string; bundle: ConfigBundle }).bundle : null;
}

beforeEach(() => {
  window.localStorage.clear();
});

describe("activation: keep the last activated bundle", () => {
  const failures: [string, () => Promise<unknown>][] = [
    ["a 304", async () => respond(304)],
    ["a network error", () => Promise.reject(new TypeError("offline"))],
    ["a timeout", () => Promise.reject(new DOMException("timed out", "TimeoutError"))],
    ["a 500", async () => respond(500)],
    ["a 503", async () => respond(503)],
    ["an unparseable body", async () => respond(200, undefined)],
    ["a body missing content", async () => respond(200, { version: 6, schemaVersion: 1, minClientVersion: "1.0.0" })],
    ["a body with a non-numeric version", async () => respond(200, { ...newer(), version: "6" })],
    ["a body that is not an object", async () => respond(200, ["bundle"])],
  ];

  for (const [name, fetcher] of failures) {
    it(`${name} keeps the active bundle`, async () => {
      seedCache();
      vi.stubGlobal("fetch", vi.fn(fetcher));
      const r = await loadBundle("1.0.0", defaults);
      expect(r).toMatchObject({ source: "cache", bundle: active });
      expect(storedBundle()).toEqual(active);
    });

    if (name !== "a 304") {
      it(`${name} with no bundle ever activated uses the in-app defaults`, async () => {
        vi.stubGlobal("fetch", vi.fn(fetcher));
        const r = await loadBundle("1.0.0", defaults);
        expect(r).toMatchObject({ source: "defaults", bundle: defaults });
        expect(storedBundle()).toBeNull();
      });
    }
  }
});

describe("activation: version ordering", () => {
  it("activates a bundle with a greater version and stores it", async () => {
    seedCache();
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, newer())));
    const r = await loadBundle("1.0.0", defaults);
    expect(r).toMatchObject({ source: "network", bundle: newer() });
    expect(storedBundle()).toEqual(newer());
  });

  it("does not activate the same version again", async () => {
    seedCache();
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, { ...active, content: { tutorials: ["changed"] } })));
    const r = await loadBundle("1.0.0", defaults);
    expect(r).toMatchObject({ source: "cache", bundle: active });
    expect(storedBundle()).toEqual(active);
  });

  it("does not roll back to a lower version", async () => {
    seedCache();
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, { ...active, version: 4 })));
    const r = await loadBundle("1.0.0", defaults);
    expect(r).toMatchObject({ source: "cache", bundle: active });
    expect(storedBundle()).toEqual(active);
  });

  it("activates the first valid bundle when none was ever activated", async () => {
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, active)));
    const r = await loadBundle("1.0.0", defaults);
    expect(r).toMatchObject({ source: "network", bundle: active });
    expect(storedBundle()).toEqual(active);
  });
});

describe("activation: partial bundles are never applied", () => {
  const required = ["version", "schemaVersion", "minClientVersion", "content"] as const;

  for (const field of required) {
    it(`rejects a bundle without ${field}`, () => {
      const partial: Record<string, unknown> = { ...newer() };
      delete partial[field];
      expect(isValidBundle(partial)).toBe(false);
      expect(shouldActivate(partial, active)).toBe(false);
      expect(shouldActivate(partial, null)).toBe(false);
    });
  }

  it("rejects a null content, a zero version and a fractional schemaVersion", () => {
    expect(isValidBundle({ ...newer(), content: null })).toBe(false);
    expect(isValidBundle({ ...newer(), version: 0 })).toBe(false);
    expect(isValidBundle({ ...newer(), schemaVersion: 1.5 })).toBe(false);
  });

  it("accepts a complete, newer bundle and refuses an equal one", () => {
    expect(isValidBundle(newer())).toBe(true);
    expect(shouldActivate(newer(), active)).toBe(true);
    expect(shouldActivate(active, active)).toBe(false);
  });

  it("never stores a partial bundle served with 200", async () => {
    seedCache();
    vi.stubGlobal("fetch", vi.fn(async () => respond(200, { version: 9, content: {} })));
    await loadBundle("1.0.0", defaults);
    expect(storedBundle()).toEqual(active);
  });
});
