# Research: niks3 pin HTTP read API

Date: 2026-12-06  
Repo context: `/run/media/zakuciael/Shared/Forks/comin` @ `d1fba021462e8bba69ada2547640ae67d8d10a92`  
niks3 `main` tip inspected: `726e36234cbbf11822424c60c26627bf0a3fd2c2`  
Branch: `research/01-niks3-pin-http-api`

## Question

What is the exact HTTP contract a comin niks3 Fetcher must use to read a pin — URL shape, response JSON fields, status codes, and whether unauthenticated GET of a public cache pin URL is sufficient — according to primary niks3 sources?

## Verdict

The pin **read** path is **not** a JSON API. A consumer does:

```http
GET /pins/{name}
```

against the **binary-cache base URL** (public S3/CDN, or the niks3 read proxy). The body is a **plain-text** Nix store path (`Content-Type: text/plain` as written to S3). There is **no** `GET /api/pins/{name}` endpoint. JSON `PinInfo` (`name`, `store_path`, `created_at`, `updated_at`) appears only on authenticated `GET /api/pins` (list-all, `write` scope).

Unauthenticated GET is sufficient on the default public read path. Reads become auth-gated only when the operator configures read gating (OIDC `read` scope and/or `MTLSBoundSubjectsRead`).

**Consumer caveat:** [nlewo/comin#207](https://github.com/nlewo/comin/pull/207) `internal/fetcher/niks3.go` unmarshals the pin URL body as JSON `PinInfo`. That does **not** match current niks3 upstream read behavior (plain text). Treat 207 as a design shape reference only for Fetcher/Executor wiring, not as the pin HTTP contract.

---

## 1. Read URL shape

| Item | Value | Source |
|------|-------|--------|
| Path | `/pins/{name}` | Wiki [Pinning](https://github.com/Mic92/niks3/wiki/Pinning); S3 key `pins/` + name in [`server/pins.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/pins.go) (`CreatePinHandler`); allowlist `pins/{name}` in [`server/proxy.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/proxy.go) (`pinRe`) |
| Methods | `GET`, `HEAD` | [`ReadProxyHandler`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/proxy.go) rejects other methods with 405 |
| Host | Cache base URL used by substituters — either public S3/CDN object URL, or niks3 server URL when `--enable-read-proxy` is on | [README](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/README.md) read path + [Private S3 Buckets](https://github.com/Mic92/niks3/wiki/Private-S3-Buckets); commit [73468ec](https://github.com/Mic92/niks3/commit/73468ec9fbfc8d4e5457400cd8fd0cc4ff7270c8) (“needed when the bucket is private”) |
| Pin name charset | `[a-zA-Z0-9._-]+`, max 256 chars | Wiki Pinning; `pinNamePattern` / `pinNameRegex` in `server/pins.go` |
| Nested paths | Not allowed (`pins/a/b` rejected by proxy allowlist) | `TestIsValidCachePath` cases in `server/proxy_test.go` |

Wiki retrieval example:

```bash
curl https://cache.example.com/pins/myapp
# Returns: /nix/store/abc123...-myapp-1.0
```

Client comment in [`client/pin.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/client/pin.go): CreatePin “makes the store path retrievable via curl `cache.domain.tld/pins/`”.

---

## 2. Response body (read path)

| Claim | Detail | Source |
|-------|--------|--------|
| Format | **Plain text**, body bytes = the store path string exactly | `CreatePinHandler` writes `[]byte(req.StorePath)` with content type `text/plain` (`server/pins.go`); `pinRe` comment: “a plain-text store path written by CreatePinHandler” (`server/proxy.go`); integration test asserts S3 object content equals store path (`TestPinProtectsFromGC` in `server/client_integration_test.go`) |
| Not JSON | No `name` / timestamps on the read object | Same sources; contrast with `PinInfo` JSON used only by list API |
| Example body | `/nix/store/<hash>-<name>` | Wiki Pinning |

There are **no** response JSON fields on the pin **read** URL. A Fetcher should `GET`, trim/use the body as the store path (as the wiki’s `nix-store -r $(curl -s …)` pattern does).

---

## 3. Status codes (read proxy / S3-backed GET)

From [`ReadProxyHandler`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/proxy.go) / `handleProxyS3Error` / [`RequireScope`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/auth.go):

| Code | When |
|------|------|
| **200** | Object found; body streamed (GET) or headers only (HEAD) |
| **304** | Conditional GET (`If-None-Match` / `If-Modified-Since`) |
| **404** | Path not allowlisted, or S3 `NoSuchKey` / missing object (unknown pin) |
| **405** | Method other than GET/HEAD |
| **401** | Read-gated and no/invalid credentials |
| **403** | Authenticated but token lacks required scope |
| **429** | S3 rate limit; may include `Retry-After: 2` |
| **502** | Other S3/proxy failures |
| **503** | Rate-limiter wait cancelled, or OIDC IdP unavailable during auth |
| **416** | Unsatisfiable `Range` (mainly NAR paths; pins are tiny) |

Direct public S3 GET (no niks3 proxy) follows the bucket/CDN’s own status behavior; the wiki still documents the same `/pins/{name}` key and plain-text body.

---

## 4. Authentication for reads

| Mode | Behavior | Source |
|------|----------|--------|
| **Default** | Reads are **public**; unauthenticated GET is enough | `readGated()` in `server/auth.go`: “Reads are public unless the operator configured a read rule somewhere, since Nix substituters present no credentials”; `RequireScope(ScopeRead, …)` short-circuits to the handler when not gated; Wiki Pinning curl examples have no auth; Private S3 Buckets: proxy “serves them to **unauthenticated** Nix clients” |
| **Read-gated** | When `MTLSBoundSubjectsRead` is non-empty **or** an OIDC provider grants `read` | `readGated()` / `MTLSBoundSubjectsRead` comments in `server/server.go`; Private S3 Buckets “Gated reads” |
| **Credentials (gated)** | `Authorization: Bearer <token>` **or** HTTP Basic (password = token, username ignored — for Nix netrc) | `requestToken` in `server/auth.go`; Private S3 Buckets netrc example |
| **Token kinds (gated)** | Static API token or OIDC token with `read` | Private S3 Buckets |

So for a typical public cache pin URL: **yes, unauthenticated GET is sufficient**. Auth headers are only needed if that cache instance is explicitly read-gated.

---

## 5. Related authenticated pin API (not the Fetcher read contract)

Registered in [`registerAPIRoutes`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/server.go):

| Method / path | Scope | Body / response |
|---------------|-------|-----------------|
| `GET /api/pins` | `write` | JSON array of `PinInfo`: `name`, `store_path`, `created_at`, `updated_at` (UTC RFC3339) |
| `POST /api/pins/{name}` | `write` (+ pin ACL) | Request JSON `{"store_path":"…"}`; success **204 No Content**; may **403** if pin name reserved for another OIDC rule |
| `DELETE /api/pins/{name}` | `admin` | **204**; **404** if missing |

There is **no** `GET /api/pins/{name}` single-pin JSON endpoint in current niks3 (`server/server.go`, `client/pin.go`).

---

## 6. Consumer reference: nlewo/comin#207

Verified against PR head (not upstream niks3):

- [`internal/fetcher/niks3.go`](https://github.com/nlewo/comin/pull/207/files): `fetch(route)` does bare `http.Client.Get(route)` with **no** auth headers, then `json.Unmarshal` into `{name, store_path, created_at, updated_at}`.
- Tests serve synthetic JSON, not plain-text store paths.
- Executor uses `pin.StorePath` and `nix-store -r` (aligned with wiki deploy pattern once the path is known).

Implication for comin’s exclusive niks3 Fetcher: configure remotes with URLs like `https://cache.example.com/pins/<pin-name>`, parse **text** body as store path; do not expect JSON unless niks3 changes. Optional later: support auth headers/netrc only if targeting read-gated caches.

---

## Primary sources

1. [Mic92/niks3 README](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/README.md) — read path vs optional read proxy  
2. [Wiki: Pinning](https://github.com/Mic92/niks3/wiki/Pinning) — curl `/pins/{name}` → store path; deploy recipe  
3. [Wiki: Private S3 Buckets](https://github.com/Mic92/niks3/wiki/Private-S3-Buckets) — proxy + gated-read auth  
4. [`server/pins.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/pins.go) — S3 write as `text/plain`; `PinInfo` for list only  
5. [`server/proxy.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/proxy.go) — GET/HEAD proxy; pin path allowlist; status handling  
6. [`server/server.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/server.go) — route registration (`/api/pins*` + read proxy)  
7. [`server/auth.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/server/auth.go) — public vs gated reads  
8. [`client/pin.go`](https://github.com/Mic92/niks3/blob/726e36234cbbf11822424c60c26627bf0a3fd2c2/client/pin.go) — client API surface (no GetPin)  
9. Commit [73468ec](https://github.com/Mic92/niks3/commit/73468ec9fbfc8d4e5457400cd8fd0cc4ff7270c8) — proxy `/pins/{name}` for private buckets  
10. [nlewo/comin#207](https://github.com/nlewo/comin/pull/207) — consumer-side JSON assumption (mismatch with niks3)
