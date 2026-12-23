# 00. System Architecture, Infrastructure & Backend Core Audit

**Scope:** Monorepo runtime topology, Docker & Nginx gateway, Go HTTP server & routing, cross-cutting middleware, PostgreSQL/Redis/S3/Mail platform adapters, Next.js App Router core, CI/CD pipelines, configuration matrix, and platform-level audit findings.

---

## 1. High-Level System Topology

CrowdFlow is deployed as a single-host Docker Compose stack behind a VPS edge Nginx (TLS terminator), using an external host-managed PostgreSQL database, a containerized Redis 7 instance, and S3-compatible object storage (MinIO in local dev, Cloudflare R2 in sandbox/production).

```text
╔══════════════════════════════════════════════════════════════════════════════════╗
║                       CROWDFLOW RUNTIME TOPOLOGY [BUILT]                         ║
╠══════════════════════════════════════════════════════════════════════════════════╣
║                                                                                  ║
║   [Browser / Mobile / Midtrans Webhook]                                          ║
║                     │ HTTPS (443)                                                ║
║                     ▼                                                            ║
║   ┌──────────────────────────────────────────────────────────────────────────┐   ║
║   │ VPS Edge Nginx (Host)  ─── TLS termination + X-Forwarded-For             │   ║
║   └─────────────────┬────────────────────────────────────────────────────────┘   ║
║                     │ HTTP -> 127.0.0.1:${NGINX_PORT:-8000}                      ║
║   ══════════════════╪═══════════════ DOCKER BRIDGE: crowdflow-net ════════════   ║
║                     ▼                                                            ║
║   ┌──────────────────────────────────────────────────────────────────────────┐   ║
║   │ Container: nginx (nginx:alpine, :80)                                     │   ║
║   │  • resolver 127.0.0.11 valid=10s   • set_real_ip_from 172.16.0.0/12      │   ║
║   │  • /       -> frontend:3000        • /api/ -> backend:8080 (max 12m)     │   ║
║   └──────────┬─────────────────────────────────────────────┬─────────────────┘   ║
║              │                                             │                     ║
║              ▼                                             ▼                     ║
║   ┌───────────────────────────────┐     ┌────────────────────────────────────┐   ║
║   │ Container: frontend           │     │ Container: backend                 │   ║
║   │ Next.js 16.2.9 (standalone)   │     │ Go 1.26.2 net/http (:8080)         │   ║
║   │ Node 20-alpine (non-root)     │     │ Alpine 3.18 [EOL] (runs as root)   │   ║
║   └───────────────────────────────┘     └──┬──────────┬──────────┬───────────┘   ║
║                                            │          │          │               ║
║                        ┌───────────────────┘          │          └───────────┐   ║
║                        ▼                              ▼                      ▼   ║
║   ┌─────────────────────────┐  ┌───────────────────────────┐  ┌──────────────┐   ║
║   │ Container: redis        │  │ Host / External Postgres  │  │ External SaaS│   ║
║   │ redis:7-alpine (:6379)  │  │ (via host.docker.internal)│  │ • CF R2 / S3 │   ║
║   │ No auth / no TLS        │  │ pgx/v5 pool (25 conns)    │  │ • Midtrans   │   ║
║   └─────────────────────────┘  └───────────────────────────┘  │ • Resend     │   ║
║                                                               │ • GoogleAuth │   ║
║                                                               │ • Turnstile  │   ║
║                                                               └──────────────┘   ║
╚══════════════════════════════════════════════════════════════════════════════════╝
```

### Trust Boundaries

```text
┌──────────────────────────────────────────────────────────────────────────────┐
│ [UNTRUSTED] Public Internet (Browsers, Mobile Scanners, Webhooks, Bots)      │
└───────────────────────────────────────┬──────────────────────────────────────┘
                                        │ TLS (VPS Edge) -> Internal Nginx
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┿━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
  TRUST BOUNDARY 1: Edge Proxy & Next.js Edge Middleware
  • Nginx strips spoofed XFF via set_real_ip_from 172.16.0.0/12 (last hop).
  • Next.js middleware checks ONLY presence of access_token cookie (no verify).
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┿━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
┌───────────────────────────────────────▼──────────────────────────────────────┐
│ [GUARDED] Go Backend (:8080) — Global Middleware: middleware.CSRF(mux)       │
│  • Auth: HS256 JWT in HttpOnly access_token cookie (stateless, 15m TTL)      │
│  • RBAC: Platform roles from JWT; Event ownership/delegation from PostgreSQL │
│  • GAPS: /api/scanner/* has ZERO auth; /api/v1/tickets/*/vault unauthed;     │
│          /api/v1/payment/webhook unsigned; /api/resale/* live despite gate   │
└───────────────────────────────────────┬──────────────────────────────────────┘
                                        │
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┿━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
  TRUST BOUNDARY 2: Data & External Infrastructure
  • PostgreSQL (DB_DSN), Redis (unauthenticated on crowdflow-net),
    S3/R2 (public CDN bucket vs private presigned bucket), Midtrans, Resend
━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━┿━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━━
```

---

## 2. Verified Tech Stack (Actual vs. Legacy Docs)

| Layer | Actual Verified Technology | Version / Notes | Stale Doc Claim |
|---|---|---|---|
| **Backend Language** | Go (`backend/go.mod`) | `1.26.2`, `CGO_ENABLED=0` static binary | — |
| **HTTP Router** | Go stdlib `net/http.ServeMux` | Go 1.22+ method/path pattern matching (`GET /events/{id}`) | — |
| **Database Driver** | `database/sql` + `github.com/jackc/pgx/v5/stdlib` | `v5.10.0`, pool 25 open / 25 idle | — |
| **Database** | PostgreSQL (external / host-managed) | Targeting PG 18 (`migrations/run_all.sql:9`) | — |
| **Cache / Locks / Sessions** | Redis 7 (`redis:7-alpine`) + `github.com/redis/go-redis/v9` | `v9.21.0`, Lua scripts (`NewScript`) | — |
| **Object Storage** | AWS SDK v2 (`service/s3`) → MinIO (local) / Cloudflare R2 (prod) | Dual bucket (`public` / `private`), path-style | — |
| **Payments** | `github.com/midtrans/midtrans-go` (`snap.Client`) | `v1.3.8` | Xendit mentioned in `.agents/01` (unused) |
| **Email** | `github.com/resend/resend-go/v2` | `v2.28.0` (mock-logs if key unset) | — |
| **Auth / Crypto** | `golang-jwt/jwt/v5`, `x/crypto/bcrypt`, `x/oauth2/google`, `google.golang.org/api/idtoken` | HS256 JWT + SHA-256 refresh sessions | ECDSA/Ed25519 QR mentioned in `.agents/02` (unused) |
| **Bot Defense** | Custom Cloudflare Turnstile client (`backend/pkg/turnstile`) | Wired only to Login & Organizer Apply | PoW & honeypots in `.agents/01` (unused) |
| **Frontend Framework** | Next.js (App Router, `output: 'standalone'`) | `16.2.9` + React `19.2.4` + TS 5 | `docs/frontend-architecture.md` claims Next 15 |
| **Styling & UI** | Tailwind CSS v4 (`@tailwindcss/postcss`), `lucide-react`, `clsx`, `tailwind-merge` | Custom components in `src/components/ui` | Docs claim `shadcn/ui`, `framer-motion`, `recharts` (none installed) |
| **State & Forms** | Zustand `5.0.14` (`persist`), React Hook Form `7.81.0`, Zod `4.4.3` | Custom `apiRequest<T>` over native `fetch` | Docs claim `axios`, TanStack Query, `src/features/` (none installed) |
| **QR & Camera** | `qrcode.react` `4.2.0`, `html5-qrcode` `2.3.8`, Web Crypto SubtleCrypto, IndexedDB | Service worker at `frontend/public/sw.js` | — |
| **Reverse Proxy** | `nginx:alpine` (`pull_policy: never`) | Dynamic Docker DNS (`127.0.0.11`) | — |

### Recommended Stack Hardening (What to Add / Upgrade)
1. **HTTP Server & Graceful Shutdown**: Replace bare `http.ListenAndServe` with configured `http.Server` (`ReadHeaderTimeout`, `ReadTimeout`, `WriteTimeout`, `IdleTimeout`) + `signal.NotifyContext`.
2. **Structured Logging & Observability**: Replace `fmt.Println`/`log.Printf` with Go stdlib `log/slog` (JSON logs, request IDs, latency metrics) + Prometheus/OpenTelemetry instrumentation.
3. **Database Migrations**: Adopt `golang-migrate` or `goose` (or ship a plain-SQL `0000_base_schema.sql` alongside `run_all.sql`) so fresh environments don't depend on an 87 KB binary `.dump` file.
4. **Redis Hardening**: Add `REDIS_PASSWORD`, timeouts (`ReadTimeout`, `WriteTimeout`, `DialTimeout`), and explicit `maxmemory-policy noeviction` for session/capacity keys (preventing silent eviction of active seat locks and GA counters).
5. **Base Runtime Image**: Upgrade `backend/Dockerfile` from EOL `alpine:3.18` to `alpine:3.21` (or `gcr.io/distroless/static-debian12:nonroot`) and run as a non-root user.
6. **Testing Infrastructure**: Add `testify` or stdlib `testing` + `miniredis` + Postgres testcontainers/CI database for Go, and Vitest/Playwright for critical frontend flows (auth refresh, checkout, scanner).

---

## 3. Backend Architecture & Route Mounting

### Domain-Driven Package Layout (`backend/internal/`)
Every business domain follows a consistent 4-file vertical slice:
- `entity.go` — domain structs & errors
- `dto.go` (in `bankaccount`, `event`, `payment`, `resale`, `venuelayout`; inlined in others) — JSON request/response mappers
- `repository.go` — raw SQL (`database/sql` + `pgx/v5`) and/or Redis operations
- `service.go` — business logic, orchestration, S3/Mail calls
- `handler.go` — `net/http` route registration, decoding, `response.JSON`/`response.Error`

### Critical Structural Quirk: Three Inconsistent Route Mount Points (`backend/main.go:93-270`)
`main.go` creates three `ServeMux` routers (`mux`, `apiV1`, `adminV1`), but **only half of the domain packages use the versioned sub-routers**:

| Router | Mount Prefix | Mounted Packages | Resulting Paths |
|---|---|---|---|
| `mux` (root) | `/` | Health check | `GET /api/health` |
| `apiV1` | `/api/v1` | `event`, `auth`, `booking`, `ticket`, `venuelayout`, `payment` | `/api/v1/events/*`, `/api/v1/auth/*`, `/api/v1/booking/*`, `/api/v1/tickets/*`, `/api/v1/my-tickets`, `/api/v1/orders*`, `/api/v1/payment/*`, `/api/v1/venues/*`, `/api/v1/layouts/*` |
| `adminV1` | `/api/v1/admin` | `admin`, `delegation` (admin routes) | `/api/v1/admin/*` |
| `mux` (root — unversioned!) | `/` | `organizer`, `delegation` (EO routes), `bankaccount`, `resale` | `/api/organizer/*`, `/api/notifications*`, `/api/users/me/bank-accounts`, `/api/resale/*` |
| `mux` (root — hardcoded v1!) | `/` | `auditor` | `/api/v1/auditor/*` |
| `mux` (root — duplicated!) | `/` | `scanner` | Both `/api/scanner/*` **AND** `/api/v1/scanner/*` |

**Impact:** Versioning to `v2` is not a one-line change as commented in `main.go:95`, and middleware path matching (`middleware/csrf.go`) already broke because of this split (e.g., `csrf.go:27` exempts `/api/v1/resale`, whereas `resale` is actually mounted at `/api/resale`).

### Standard Response Envelope (`backend/internal/response/response.go`)
All endpoints return:
```json
// Success
{ "success": true, "data": { ... } }

// Error
{ "success": false, "error": { "code": "ERROR_CODE", "message": "Human readable" } }
```
*Note:* `APIError.Details` exists on the struct but `response.Error()` has no parameter to populate it.

---

## 4. Cross-Cutting Middleware & Platform Adapters

### 4.1 Auth & RBAC Middleware (`backend/internal/middleware/auth.go`)
- **`Authenticate`**: Parses `access_token` cookie (HS256 only), puts `*UserClaims{UserID, Email, Roles}` into `r.Context()`. **Does NOT check Redis blacklist or DB user status** — suspended users or revoked roles remain authorized until `ACCESS_TOKEN_TTL` (15m) expires.
- **`OptionalAuthenticate`**: Same parsing, passes through without claims on missing/invalid token.
- **`RequirePlatformRole(allowedRoles...)`**: Checks JWT `claims.Roles`; `"Super Admin"` automatically bypasses all checks.
- **`RequireEventRole(roleName)`**: Queries `user_roles JOIN roles` for `(user_id, event_id, role_name)`. If `roleName == "Event Organizer"` and no direct row exists, falls back to `eventAccessQuery` (owner OR active `organizer_delegations`).
- **`RequireEventOwnership`**: Runs `eventAccessQuery` against `r.PathValue("id")`. Super Admin bypasses.

### 4.2 Global CSRF Middleware (`backend/internal/middleware/csrf.go`)
Wraps the entire root `mux` (`http.ListenAndServe(":8080", middleware.CSRF(mux))`). Enforces double-submit cookie (`csrf_token` cookie == `X-CSRF-Token` header) on non-safe methods (`POST`, `PUT`, `PATCH`, `DELETE`).
- **Overly broad bypasses (`csrf.go:21-29`)**:
  - Auth bootstrap: `/api/v1/auth/{login,register,google,logout,forgot-password,send-otp,reset-password}`
  - Payments: **ALL** `/api/v1/payment/*` (not just `/webhook`)
  - Scanner: **ALL** `/api/scanner/*` and `/api/v1/scanner/*`
  - Tickets: **ALL** `/api/v1/tickets*`
  - Resale: `/api/v1/resale*` (dead — actual route is `/api/resale/*`)
  - Substring match: ANY path containing `/request-otp` or `/verify-otp`
- Uses plain `cookie.Value != headerToken` instead of `subtle.ConstantTimeCompare`.

### 4.3 Rate Limiter (`backend/internal/middleware/ratelimit.go`)
Fixed-window IP counter in Redis (`ratelimit:{prefix}:{clientIP}`). Fails open on Redis error.
- Wired ONLY to: `POST /api/v1/auth/login` (10 / 15m) and `POST /api/v1/auth/refresh` (60 / 15m).
- **Not wired** to: `/auth/register`, `/auth/forgot-password`, `/auth/reset-password`, `/auth/send-otp`, `/booking/holds`, `/orders`, `/tickets/*/request-otp`, `/tickets/*/verify-otp`, `/scanner/*`.
- Uses two separate commands (`Incr` then `Expire` when `count == 1`) — non-atomic: a crash between them creates a key with no TTL (permanent IP ban).
- `clientIP()` trusts the **last** entry in `X-Forwarded-For`, which relies strictly on Nginx's `set_real_ip_from 172.16.0.0/12; real_ip_header X-Forwarded-For; real_ip_recursive on;`.

### 4.4 Database & Migrations (`backend/internal/platform/database/postgres.go`, `backend/migrations/`)
- **Connection Pool**: `MaxOpenConns: 25`, `MaxIdleConns: 25`, `ConnMaxLifetime: 5m`, `ConnMaxIdleTime: 5m` (hardcoded in `main.go:68-74`).
- **Hidden Boot DDL (`postgres.go:38-54`)**: `EnsureSchema(db)` runs `ALTER TABLE tickets/events` and `CREATE TABLE IF NOT EXISTS ticket_access_otps` silently on every server boot (`_, _ = db.Exec(query)`), bypassing the migration ledger.
- **Migration Ledger (`backend/migrations/run_all.sql`)**:
  - Manual `psql "$DB_DSN" -f backend/migrations/run_all.sql` runner.
  - Keyed by **filename** in `crowdflow_migrations` because three version numbers are duplicated: `0008` (`scanner_system`, `venue_layouts`), `0011` (`qr_ticket_tokens`, `seat_tiering`), `0014` (`dynamic_ticket_v2`, `venue_postal_code`).
  - **8 migrations are non-atomic** (no `BEGIN/COMMIT`): `0005`, `0006`, `0007`, `0008_scanner_system`, `0013`, `0015`, `0017`, `0018`.
  - **No plain-SQL base schema**: `backend/db/crowdflow-1782101431.sql` is **0 bytes**; the base schema exists only as an 87 KB binary `pg_dump -Fc` file (`crowdflow-1782101431-custom.sql`).
  - An abandoned `schema_migrations` table from an earlier tool still lives in production databases.

### 4.5 Redis Keyspace Inventory (`backend/internal/platform/redisclient/redis.go`)

| Key Pattern | Type | TTL | Owner Package | Purpose & Risk |
|---|---|---|---|---|
| `session:{familyID}` | Hash | `30d` (absolute) | `auth` | Refresh-token family (`user_id`, `secret_hash`, `created_at`) |
| `user_sessions:{userID}` | Set | `30d` | `auth` | Active session family IDs for `logout-all` |
| `pwd_reset:{token}` | String | `1h` | `auth` | Password reset token → email |
| `ratelimit:{prefix}:{ip}` | Int | `15m` | `middleware` | Login (10/15m) & Refresh (60/15m) fixed window |
| `lock:event:{eventID}:seat:{seatID}` | String | `10m` | `booking` | Seated reservation lock (`value = holdToken`) |
| `event:ticket_tier:{tierID}:capacity` | Int | **NONE (`0`)** | `booking` | Remaining GA quota — **leaks permanently on hold expiry!** |
| `hold:{holdToken}` | String (JSON) | `10m` | `booking` | Hold metadata (`HoldRequest` — missing `user_id`) |

### 4.6 Object Storage (`backend/internal/storage/s3.go`)
- **Dual-bucket isolation**:
  - `S3_PUBLIC_BUCKET_NAME` (`crowdflow-public` / `crowdflow-dev-public`): Event covers (`events/covers/*`), `Cache-Control: public, max-age=31536000`, served directly via CDN `S3_PUBLIC_BASE_URL`.
  - `S3_PRIVATE_BUCKET_NAME` (`crowdflow-private` / `crowdflow-dev-private`): KYB docs (`organizers/documents/*`) and event compliance docs (`events/{id}/documents/*`), accessible only via short-lived SigV4 presigned URLs (2m on-demand, 15m on legacy `GetApplication`).
- **Dual-endpoint SigV4 design**: `S3_ENDPOINT` (container-internal `http://minio:9000`) vs `S3_PUBLIC_ENDPOINT` (browser-reachable `http://localhost:9000`) so presigned URLs sign the exact `Host` header browsers send.
- Uses deprecated AWS SDK v2 `aws.EndpointResolverWithOptionsFunc`.

### 4.7 Email Adapter (`backend/internal/mail/service.go`)
- Uses Resend SDK (`resend-go/v2`). If `RESEND_API_KEY` is empty, logs `[MAIL MOCK]` and returns `nil`.
- **HTML Injection**: All 3 templates (`SendOTP`, `SendPasswordReset`, `SendETicket`) interpolate strings directly with `fmt.Sprintf` without `html.EscapeString`.
- `SendETicket` embeds third-party QR image URL `https://api.qrserver.com/v1/create-qr-code/?size=250x250&data={orderID}`.

---

## 5. Frontend Core Architecture (`frontend/`)

- **Next.js 16.2.9 App Router** (`output: 'standalone'`), served behind Nginx (`/` → `frontend:3000`).
- **Route Groups**:
  - Public: `/`, `/events`, `/events/[event_id]`, `/business`, `/login`, `/register`, `/forgot-password`, `/verify-email`, `/orders/[order_id]`, `/[event_slug]/[ticket_id]`, `/scanner/[eventId]`
  - `(user)`: `/checkout/[event_id]`, `/orders`, `/profile`, `/profile/history`
  - `(console)`: `/organizer/*`, `/auditor/*`, `/admin/*`
  - `(venue-designer)`: `/venue-designer`, `/venue-designer/edit`
  - Gated/Dormant: `/resale/*`, `/profile/payments` (redirected in `middleware.ts`)
- **Edge Middleware (`frontend/src/middleware.ts`)**:
  - Redirects `/resale*` → `/`, `/profile/payments*` → `/profile`, plus typo aliases (`SMART_REDIRECT_ALIASES`).
  - Protects `/profile`, `/orders`, `/checkout`, `/admin`, `/auditor`, `/organizer`, `/venue-designer` by checking **only `Boolean(request.cookies.get("access_token")?.value)`** (does not verify JWT, cannot see `refresh_token` scoped to `/api/v1/auth` → breaks silent refresh on page reload after 15m!).
- **API Client (`frontend/src/utils/api.ts`)**:
  - `apiRequest<T>` sets `Content-Type: application/json` (skipping `FormData`), injects `X-CSRF-Token` from `csrf_token` cookie on mutating verbs, handles Nginx HTML `413` gracefully, and performs **single-flight silent token refresh** (`inflightRefresh`) on `401` before replaying once.
  - **Known Import Cycle (Graphify)**: `frontend/src/lib/api/auth.ts` ↔ `frontend/src/lib/store/authStore.ts` (worked around in `api.ts` via lazy `await import("@/lib/store/authStore")`).
- **Service Worker (`frontend/public/sw.js`)**: Uses stale-while-revalidate on **all** same-origin `GET` responses (`response.type === "basic"`) without excluding `/api/*`, risking cached stale/private API payloads.
- **`next.config.ts` quirks**: Still contains legacy dev rewrite `/admin/:path* -> http://localhost:3001/admin/:path*`; `images.remotePatterns` only allows `localhost:9000` and `images.unsplash.com` (missing R2 production domain).

---

## 6. Deployment, CI/CD & Configuration Matrix

### CI/CD Pipeline (`.github/workflows/deploy-pipeline.yaml`, `deploy-main.sh`, `deploy-dev.sh`)
- Push to `dev` → SSH to `/var/www/crowdflow-sandbox/app` → `bash deploy-dev.sh` (`git pull`, `docker compose up --build -d`, force-recreate `nginx`, `docker image prune -f`).
- Push to `main` → GitHub Environment `production` approval gate → SSH to `/var/www/crowdflow-production/app` → `bash deploy-main.sh`.
- **Gaps**:
  - **Zero CI quality gates**: Neither `go test`, `go vet`, `npm run lint`, nor `npm run build` run in GitHub Actions before SSH deployment.
  - **Zero migration automation**: Schema changes are applied manually via `psql` before deployment.
  - **Zero rollback mechanism**: In-place `git pull` + container rebuild on VPS; `docker compose.yml` sets `DEV_MODE=true` statically in `environment:` (lines 38-39) — **CRITICAL**: unless overridden on prod VPS, `DEV_MODE=true` disables `Secure` cookies and weakens `JWT_SECRET` enforcement!

### Complete Environment Variable Matrix

| Variable | Service | Required? | Default / Fallback | Purpose |
|---|---|---|---|---|
| `DB_DSN` | Backend | **Yes (fatal)** | None | PostgreSQL connection string (`backend/.env`) |
| `REDIS_ADDR` | Backend | No | `localhost:6379` (`redis:6379` in compose) | Redis address |
| `DEV_MODE` | Backend | No | `false` (**`true` hardcoded in `docker-compose.yml`!**) | Disables `Secure` cookie flag & `JWT_SECRET` requirement |
| `JWT_SECRET` | Backend | Prod only | `"crowdflow_dev_jwt_secret"` in dev | HS256 signing key |
| `ACCESS_TOKEN_TTL` | Backend | No | `15m` | Access JWT & cookie lifetime |
| `REFRESH_TOKEN_TTL` | Backend | No | `720h` (30d) | Redis refresh session & cookie lifetime |
| `GOOGLE_CLIENT_ID` | Backend | No | Hardcoded client ID in `main.go:119` | Google OAuth 2.0 client ID |
| `GOOGLE_CLIENT_SECRET` | Backend | OAuth | `""` | Google OAuth 2.0 client secret |
| `GOOGLE_REDIRECT_URI` | Backend | OAuth | `http://localhost/api/v1/auth/google/callback` | Google OAuth callback URL |
| `FRONTEND_URL` | Backend | Recommended | `Origin` / `X-Forwarded-Host` / `http://localhost:3000` | Base URL for OAuth redirects & password reset emails |
| `S3_ENDPOINT` | Backend | Storage | `""` | Backend-reachable S3/R2/MinIO endpoint |
| `S3_PUBLIC_ENDPOINT` | Backend | Local Docker | Falls back to `S3_ENDPOINT` | Browser-reachable endpoint for SigV4 presigning |
| `S3_ACCESS_KEY_ID` | Backend | Storage | `""` | S3/R2 access key |
| `S3_SECRET_ACCESS_KEY` | Backend | Storage | `""` | S3/R2 secret key |
| `S3_PUBLIC_BUCKET_NAME` | Backend | Storage | `""` (`crowdflow-public`) | Public CDN assets bucket |
| `S3_PRIVATE_BUCKET_NAME` | Backend | Storage | `""` (`crowdflow-private`) | Private KYB & compliance docs bucket |
| `S3_REGION` | Backend | No | `"auto"` | S3 signing region |
| `S3_PUBLIC_BASE_URL` | Backend | Prod CDN | `""` (auditor defaults `localhost:9000/crowdflow-public`) | Public CDN base URL |
| `MIDTRANS_SERVER_KEY` | Backend | Payments | `""` (`SB-` prefix → sandbox) | Midtrans Snap API server key |
| `MIDTRANS_ENV` | Backend | No (undocumented) | Auto from key prefix | Explicit `"production"` / `"sandbox"` override |
| `RESEND_API_KEY` | Backend | Email | `""` (mock-logs if unset) | Resend API key |
| `RESEND_FROM_EMAIL` | Backend | No | `"CrowdFlow <onboarding@resend.dev>"` | Sender header |
| `TURNSTILE_SECRET_KEY` | Backend | Bot guard | Hardcoded `DefaultTestSecret` (always passes!) | Cloudflare Turnstile secret |
| `TURNSTILE_REQUIRED` | Backend | Bot guard | `""` (empty token passes unless `"true"`) | Enforces non-empty Turnstile token |
| `NEXT_PUBLIC_MIDTRANS_CLIENT_KEY` | Frontend | Payments | `""` (`SB-` prefix → sandbox Snap.js) | Client-side Midtrans Snap key |
| `NEXT_PUBLIC_TURNSTILE_SITE_KEY` | Frontend | Bot guard | `""` | Client-side Turnstile site key |
| `BACKEND_URL` | Frontend | Docker build/run | `http://backend:8080` (prod) / `http://localhost:8080` | Next.js `/api/*` rewrite target |
| `NGINX_PORT`, `BACKEND_PORT`, `FRONTEND_PORT` | Compose | Multi-env VPS | `8000`, `8080`, `3000` | Host loopback port bindings |

---

## 7. Platform-Level Audit Findings (Ponytail-Review)

### Must Fix
1. **`DEV_MODE=true` hardcoded in `docker-compose.yml`** (`docker-compose.yml:39`)
   - **What this is:** Compose `environment:` overrides `env_file:` (`backend/.env`).
   - **Problem:** Production deploys run `docker compose up --build -d` (`deploy-main.sh:34`), inheriting `DEV_MODE=true`, which strips the `Secure` flag from `access_token`/`refresh_token`/`csrf_token` cookies and allows starting without `JWT_SECRET`.
   - **Fix:** Remove `DEV_MODE=true` from `docker-compose.yml` and set it only in local `backend/.env`.
   - **If we skip it:** Session cookies can be transmitted over plaintext HTTP and prod can boot with the hardcoded dev JWT secret.

2. **Turnstile bypass in `backend/pkg/turnstile/turnstile.go`** (`turnstile.go:22, 28-45`)
   - **What this is:** Shared bot-verification client used by Login and Organizer Apply.
   - **Problem:** Any caller sending a token prefixed with `"1x000000"` passes unconditionally even in production; empty tokens pass unless `TURNSTILE_REQUIRED=true`; `DefaultTestSecret` is hardcoded and bypasses verification.
   - **Fix:** Remove the `"1x000000"` bypass in prod, fail closed when `!devMode && secretKey == ""`, and never accept empty tokens in production.
   - **If we skip it:** Automated bots trivially bypass Turnstile across every guarded endpoint.

3. **No HTTP server timeouts or graceful shutdown** (`backend/main.go:273`)
   - **What this is:** The Go API server entrypoint.
   - **Problem:** `http.ListenAndServe(":8080", ...)` has infinite read/write/idle timeouts (Slowloris DoS vulnerability) and terminates immediately on `SIGTERM` during `deploy-main.sh`, aborting in-flight checkouts and Midtrans webhooks.
   - **Fix:** Use `&http.Server{Addr: ":8080", Handler: ..., ReadHeaderTimeout: 5*time.Second, ReadTimeout: 30*time.Second, WriteTimeout: 60*time.Second, IdleTimeout: 120*time.Second}` with `signal.NotifyContext` + `Shutdown(15s)`.
   - **If we skip it:** Every deployment risks mid-transaction drops and a handful of slow clients can exhaust file descriptors.

4. **Overly permissive CSRF bypasses** (`backend/internal/middleware/csrf.go:21-29`)
   - **What this is:** Global double-submit CSRF protection.
   - **Problem:** Exempts all `/api/v1/payment/*`, `/api/v1/tickets*`, `/api/scanner/*`, and any path containing `/request-otp` or `/verify-otp`.
   - **Fix:** Narrow bypass strictly to `/api/v1/payment/webhook` (which uses Midtrans HMAC verification) and unauthenticated auth bootstrap endpoints; use `subtle.ConstantTimeCompare`.
   - **If we skip it:** Cross-site POSTs can trigger state changes on ticket/payment/scanner routes.

### Should Fix
5. **Backend container runs as root on EOL Alpine 3.18** (`backend/Dockerfile:10-15`)
   - **Problem:** Alpine 3.18 reached end-of-life in May 2025 (no security patches), and the binary runs as `root` in `/root`.
   - **Fix:** Switch runtime stage to `alpine:3.21` (or distroless nonroot) and add a non-root `USER`.

6. **Hidden boot DDL & missing plain-SQL base schema** (`backend/internal/platform/database/postgres.go:38-54`, `backend/db/crowdflow-1782101431.sql`)
   - **Problem:** `EnsureSchema` runs silent `ALTER/CREATE` statements on every boot outside `crowdflow_migrations`, while the base schema SQL file is 0 bytes (only a binary dump exists).
   - **Fix:** Remove `EnsureSchema` (already covered by `0014_dynamic_ticket_v2.sql`) and commit a plain-SQL `0000_base_schema.sql` exported via `pg_dump --schema-only`.

7. **Service Worker caches same-origin `/api/*` GET responses** (`frontend/public/sw.js:38-59`)
   - **Problem:** Stale-while-revalidate caches every 200 `basic` GET request including authenticated API JSON (`/api/v1/my-tickets`, `/api/scanner/dashboard/*`).
   - **Fix:** Add `if (url.pathname.startsWith("/api/")) return;` before caching.

8. **CI pipeline deploys straight to prod/sandbox with zero tests or build checks** (`.github/workflows/deploy-pipeline.yaml`)
   - **Problem:** Broken Go or TypeScript code reaches the VPS and breaks live containers during rebuild.
   - **Fix:** Add a prerequisite `ci` job running `go test ./...`, `go vet ./...`, `npm run lint`, and `npm run build`.

9. **Email HTML injection in `internal/mail/service.go`** (`mail/service.go:38-119`)
   - **Problem:** Event titles, venues, and purposes are interpolated via `fmt.Sprintf` without escaping.
   - **Fix:** Switch to `html/template`.

10. **Non-atomic Redis rate limiter & unauthenticated Redis** (`middleware/ratelimit.go:24-31`, `docker-compose.yml:47-55`)
    - **Problem:** `Incr` + `Expire` race can permanently lock out an IP; Redis has no password or `maxmemory-policy`.
    - **Fix:** Use a 3-line Lua script for `INCR` + `EXPIRE NX` and pass `--maxmemory-policy noeviction` (plus `REDIS_PASSWORD` if ever exposed beyond localhost bridge).

### Nice to Have
11. **Normalize all backend routes under `/api/v1/`** (`backend/main.go:219-270`) and remove dead `next.config.ts` `/admin/:path* -> localhost:3001` dev rewrite (`frontend/next.config.ts:18-23`).
12. **Break `auth.ts` ↔ `authStore.ts` circular import** flagged by Graphify by moving shared `AuthUser` types into `frontend/src/types/auth.ts`.
