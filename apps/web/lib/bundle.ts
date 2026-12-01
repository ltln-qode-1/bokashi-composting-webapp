import type { components } from "@bokashi/contracts/openapi";

export type ConfigBundle = components["schemas"]["ConfigBundle"];

export const BUNDLE_STORAGE_KEY = "bundle.cache.v1";
/** Mirrors the API default (BUNDLE_POLL_FLOOR); the server enforces it. */
export const POLL_FLOOR_MS = 60 * 60 * 1000;

interface Cached {
  etag: string;
  bundle: ConfigBundle;
}

export type BundleSource = "network" | "cache" | "defaults";

export interface BundleResult<D> {
  /** The bundle to show: fresh, the last activated one, or the in-app defaults. */
  bundle: ConfigBundle | D;
  source: BundleSource;
  /** True when the server said this client is below minClientVersion. */
  upgradeRequired: boolean;
}

const isPositiveInt = (v: unknown): v is number => typeof v === "number" && Number.isInteger(v) && v >= 1;

/** True only for a complete bundle: every required field present and well typed. */
export function isValidBundle(b: unknown): b is ConfigBundle {
  if (typeof b !== "object" || b === null) return false;
  const o = b as Record<string, unknown>;
  return (
    isPositiveInt(o.version) &&
    isPositiveInt(o.schemaVersion) &&
    typeof o.minClientVersion === "string" &&
    typeof o.content === "object" &&
    o.content !== null &&
    !Array.isArray(o.content)
  );
}

/** A candidate activates only when it is valid and newer than the active bundle (or none is active). */
export function shouldActivate(candidate: unknown, active: ConfigBundle | null): candidate is ConfigBundle {
  return isValidBundle(candidate) && (!active || candidate.version > active.version);
}

function readCache(): Cached | null {
  try {
    const raw = window.localStorage.getItem(BUNDLE_STORAGE_KEY);
    return raw ? (JSON.parse(raw) as Cached) : null;
  } catch {
    return null;
  }
}

function writeCache(c: Cached): void {
  try {
    window.localStorage.setItem(BUNDLE_STORAGE_KEY, JSON.stringify(c));
  } catch {
    // Storage full or blocked: the next load simply refetches.
  }
}

/**
 * Loads the config bundle with a conditional fetch. Whatever goes wrong (network
 * off, 426, 429, 5xx) the caller still gets the last activated bundle, or the
 * in-app defaults when none was ever stored.
 */
export async function loadBundle<D>(clientVersion: string, defaults: D): Promise<BundleResult<D>> {
  const cached = readCache();
  const fallback = (upgradeRequired: boolean): BundleResult<D> =>
    cached
      ? { bundle: cached.bundle, source: "cache", upgradeRequired }
      : { bundle: defaults, source: "defaults", upgradeRequired };

  const headers: Record<string, string> = { "X-Client-Version": clientVersion, Accept: "application/json" };
  if (cached) headers["If-None-Match"] = cached.etag;

  let res: Response;
  try {
    res = await fetch("/api/config/bundle", { headers });
  } catch {
    return fallback(false);
  }

  if (res.status === 304 && cached) return { bundle: cached.bundle, source: "cache", upgradeRequired: false };
  if (res.status === 426) return fallback(true);
  if (res.status !== 200) return fallback(false);

  const etag = res.headers.get("ETag");
  try {
    const bundle: unknown = await res.json();
    if (!etag || !shouldActivate(bundle, cached?.bundle ?? null)) return fallback(false);
    writeCache({ etag, bundle });
    return { bundle, source: "network", upgradeRequired: false };
  } catch {
    return fallback(false);
  }
}
