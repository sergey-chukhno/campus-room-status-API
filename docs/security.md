# Security Architecture & Controls — RoomStatusCampus

This document summarizes the defense-in-depth security controls implemented across the codebase, HTTP boundary, database layer, outbound webhooks, CI pipeline, and Docker container.

---

## 1. Authentication & Access Control

- **Public Read-Only Surface:** Mandatory JVSI endpoints (`/buildings`, `/rooms*`, `/health`), read-only analytics (`/analytics/*`), SSE (`/events/stream`), and OpenAPI (`/docs`, `/openapi.yaml`) are intentionally public and contain **zero PII** (no user credentials, no admin keys).
- **Admin Endpoints (`/api/v1/admin/*`):** Protected by `AdminAuthMiddleware`, validating `X-API-Key` or `Authorization: Bearer <key>` against `ADMIN_API_KEYS` using **constant-time comparison** (`crypto/subtle.ConstantTimeCompare`) to prevent timing side-channels.
- **Multi-Campus Isolation:** Every SQL query, closure mutation, analytics aggregation, SSE stream, and webhook operation scopes strictly by `campus_id`.

---

## 2. Two-Stage SSRF Protection for Outbound Webhooks (`internal/webhook/security.go`)

Because outbound webhooks allow admins to supply arbitrary destination URLs, RoomStatusCampus enforces two-stage SSRF protection:

1. **Stage 1 — Registration-Time Validation (`ValidateTargetURL`):**
   - Requires `https://` (`http://` is permitted **only** when `WEBHOOK_ALLOW_HTTP_DEV=true`, which `config.Load()` hard-blocks when `APP_ENV=production`).
   - Rejects embedded credentials (`user:pass@host`), non-HTTP(S) schemes (`file://`, `gopher://`), `localhost`, `*.localhost`, `*.local`, `*.internal`, and `metadata.google.internal`.
   - Rejects literal IPs in loopback (`127.0.0.0/8`, `::1`), RFC 1918 private networks (`10/8`, `172.16/12`, `192.168/16`), CGNAT (`100.64/10`), IPv6 ULA (`fc00::/7`), link-local / cloud metadata (`169.254.0.0/16`, `fe80::/10`), unspecified (`0.0.0.0/8`, `::`), and multicast ranges.
2. **Stage 2 — Dial-Time Validation & Redirect Blocking (`NewSafeHTTPClient`):**
   - Custom `http.Transport.DialContext` resolves DNS and verifies **every returned IP** against `IsBlockedIP` right before opening the TCP socket, then dials the verified IP directly (**defeats DNS rebinding**).
   - `CheckRedirect` returns `http.ErrUseLastResponse` (**defeats `302 -> http://169.254.169.254/` redirect tricks**).
   - Bounded 10-second timeout and 4 KiB response body drain limit.

---

## 3. Webhook Authenticity — HMAC-SHA256 Signing

Every outbound webhook `POST` with a configured signing secret includes:
- `X-RoomStatus-Event`: event type (`room.status_changed`, `closure.created`, `closure.deleted`)
- `X-RoomStatus-Delivery`: RFC 4122 UUID v4 event ID (for receiver idempotency)
- `X-RoomStatus-Signature`: `sha256=<hex(HMAC-SHA256(secret, rawBodyBytes))>`

Signing secrets (`signing_secret_ref`, supporting `ENV:<VAR_NAME>`) are **never logged** and **never returned** in API responses (`GET/POST /api/v1/admin/webhooks` expose only `has_signing_secret: true|false`).

Receivers should verify `X-RoomStatus-Signature` over the raw HTTP request body bytes using constant-time comparison (`hmac.Equal` in Go, `crypto.timingSafeEqual` in Node.js, `hmac.compare_digest` in Python).

---

## 4. Data, Input & HTTP Boundary Controls

| Threat | Control |
|---|---|
| **SQL Injection** | 100% parameterized `pgx/v5` queries (`$1, $2, ...`); zero SQL string concatenation |
| **Secret Leakage in Logs** | `config.Config` implements `slog.LogValuer` redacting `DATABASE_URL` and `ADMIN_API_KEYS` |
| **CSV Formula Injection (DDE)** | `analytics.sanitizeCSVCell` prefixes leading `=`, `+`, `-`, `@`, `\t`, `\r` with `'` |
| **Denial of Service (DoS)** | Per-IP token-bucket `IPRateLimiter`, `BodyLimitMiddleware` (1 MiB), `http.Server` timeouts (`ReadHeaderTimeout: 5s`, `ReadTimeout: 15s`, `WriteTimeout: 30s`), 90-day max analytics query window, bounded SSE channels (`64`) |
| **Browser / MIME Sniffing** | `SecurityHeadersMiddleware` sets `X-Content-Type-Options: nosniff`, `X-Frame-Options: DENY`, `Referrer-Policy: no-referrer`, and `Permissions-Policy` |
| **Demo Data in Production** | `config.Load()` refuses startup if `SEED_DEMO_DATA=true` or `WEBHOOK_ALLOW_HTTP_DEV=true` when `APP_ENV=production` |

---

## 5. Automated Security Pipeline & Container Hardening

- **SAST (`gosec`):** Enabled in `.golangci.yml` and enforced on every PR in GitHub Actions.
- **Dependency & Stdlib CVE Scanning (`govulncheck`):** Runs on every PR with `check-latest: true` on Go `1.26.x`.
- **Container Hardening (`Dockerfile`):** Multi-stage build producing a minimal Alpine runtime image running as non-root `appuser` (`UID 10001`) with no Go toolchain or build artifacts present at runtime.
