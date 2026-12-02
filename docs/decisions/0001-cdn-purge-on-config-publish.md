# 0001 - CDN purge policy on config publish

Ticket: BCW-251 (REQ-7, research task T-platform-events-19, Q-config-versioning-5)
Status: decided (operator delegated the choice; conservative option taken)

DECISION: Do not purge a CDN on config publish. Clients revalidate against the origin by strong ETag (`GET /api/config/bundle`, BCW-248); no vendor purge call is made and no CDN credentials are required.

## Mechanism

- Publish writes a new `config_versions` row. The bundle handler (`apps/api/internal/bundle`) derives the strong ETag from the SHA-256 of the exact response body, so any published change yields a new ETag.
- Live responses carry `Cache-Control: private, max-age=<polling floor>` and `Vary: X-Client-Version`. `private` tells shared caches (a CDN) not to store the response, so there is nothing at the edge to purge. Fallback responses use `no-cache`.
- Clients send `If-None-Match` (`apps/web/lib/bundle.ts`) and get `304` when unchanged, or the new bundle once the polling floor has elapsed. The polling floor (default one hour) is therefore the upper bound on propagation delay after publish.
- The content-delivery endpoints (`apps/api/internal/contentdelivery`) use `Cache-Control: no-cache`, i.e. always revalidate with the origin.

## Reason

- No hosting vendor / CDN has been chosen, so a purge call cannot be named or tested, and it would need a vendor API key not provisioned in Deploy > Env.
- Origin ETag already gives correctness: a stale copy is never served as current after revalidation, and the origin is a single Go service backed by Postgres, so 304s are cheap.
- Purge-on-publish would add a failure mode (publish succeeds, purge fails) that needs retry and alerting.

## Alternatives considered

1. Purge the CDN on publish (vendor purge-by-URL/surrogate-key call from the publish job). Gives faster propagation at the edge, but needs a vendor, credentials and a purge interface. Rejected for now.
2. Short `s-maxage` at the edge plus ETag. Still adds an edge cache whose staleness window must be reasoned about. Rejected for now.

## Revisit when

A CDN is put in front of `/api/config/bundle` and the polling floor is too slow for publish-to-client latency. Then add a purge interface (vendor base URL and key read from the environment, no-op by default) called after the publish commit, and change the bundle `Cache-Control` from `private` accordingly.

## Client bundle delivery (T-platform-events-18)

Aligned: delivery relies on origin ETag and `If-None-Match` only; no purge hook is part of the bundle delivery task. The shipped behavior (BCW-248) already matches, so no code change is needed.
