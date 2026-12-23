# 01. Authentication, Identity, Sessions & RBAC

**Status:** Live (production hardening required)  
**Backend:** `backend/internal/auth/*`, `backend/internal/middleware/{auth,csrf,ratelimit}.go`, `backend/pkg/turnstile/turnstile.go`  
**Frontend:** `frontend/src/app/{login,register,forgot-password,verify-email}/*`, `frontend/src/components/auth/*`, `frontend/src/lib/api/auth.ts`, `frontend/src/lib/store/authStore.ts`, `frontend/src/utils/api.ts`, `frontend/src/middleware.ts`

---

## 1. Product Overview

Manages user registration, native email/password login, Google OAuth 2.0 sign-in, rotating refresh-token sessions, password reset, user profile management, and multi-tier Role-Based Access Control (platform-wide roles + event-scoped roles + co-organizer delegation fallback).

### Role Hierarchy & Landing Paths
| Database Role (`roles.role_name`) | Priority (`auth/handler.go:21-26`) | Frontend Normalized Role (`authStore.ts`) | Default Post-Login Path |
|---|---|---|---|
| `Super Admin` | 4 (bypasses all RBAC guards) | `super_admin` | `/admin` |
| `Auditor` | 3 | `auditor` | `/auditor` |
| `Event Organizer` | 2 | `verified_organizer` | `/organizer` |
| `User` (default `role_id = 5`) | 1 | `user` | `/` |
| *(Frontend-only type)* | — | `gate_scanner` | `/` |

---

## 2. How It Works (End-to-End Flows)

### 2.1 Native Login & Rotating Refresh Session Flow

```mermaid
sequenceDiagram
    participant B as Browser (Next.js)
    participant N as Nginx
    participant G as Go Auth Handler
    participant R as Redis
    participant P as PostgreSQL

    B->>N: POST /api/v1/auth/login {email, password, turnstile_token}
    N->>G: Forward + X-Forwarded-For
    G->>R: RateLimit("login", 10/15m)
    G->>G: turnstile.VerifyToken()
    G->>P: GetByEmail + bcrypt.CompareHashAndPassword
    G->>P: Fetch platform roles (user_roles WHERE event_id IS NULL)
    G->>G: Sign HS256 access_token (15m) + random refresh secret
    G->>R: TxPipeline: HSET session:{familyID} + SADD user_sessions:{uid} (TTL 30d)
    G-->>B: 200 {user_id, email, full_name, role} + Set-Cookie (access, refresh, csrf)

    Note over B,G: After 15m, API call receives 401
    B->>G: POST /api/v1/auth/refresh (Cookie: refresh_token + X-CSRF-Token)
    G->>R: Lua rotateScript (CAS sha256(secret); reuse deletes entire family!)
    G->>P: Re-fetch user + current platform roles
    G-->>B: 200 + rotated access_token & refresh_token cookies
    B->>G: Replay original request once (single-flight inflightRefresh)
```

### 2.2 Google OAuth 2.0 Flow
1. Browser navigates directly to `GET /api/v1/auth/google/login` (backend redirect pattern).
2. Backend generates random `oauth_state`, stores it in `oauth_state` cookie (`MaxAge=300`, `HttpOnly`), and returns `307` to Google consent screen (`openid email profile`).
3. Google redirects to `GET /api/v1/auth/google/callback?state=...&code=...`.
4. Backend verifies state cookie match, exchanges code via `oauth2.Config.Exchange`, validates ID token via `idtoken.Validate`, looks up user by email or JIT-creates account (`auth_provider='google'`, `verification_status='verified'`, `password_hash=NULL`), issues JWT + Redis refresh session, sets auth cookies, and `307`-redirects to `${FRONTEND_URL}/{roleHome}`.

### 2.3 Frontend Session Restoration & Route Guards
- **Edge Middleware (`frontend/src/middleware.ts`)**: Checks `access_token` cookie presence on `/profile`, `/orders`, `/checkout`, `/admin`, `/auditor`, `/organizer`, `/venue-designer`; redirects missing cookie to `/login?from={pathname}`.
- **`SessionProvider.tsx`**: Mounted in root `app/layout.tsx`; runs `GET /api/v1/auth/me` once on mount to sync Zustand `useAuthStore` (persisted in `localStorage["crowdflow_auth"]`).
- **`AuthGuard.tsx`**: Mounted in console/user layouts; re-fetches `/api/v1/auth/me`, checks `normalizeUserRole(user.role)` (`super_admin` bypasses), renders fallback or redirects on mismatch.

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `github.com/golang-jwt/jwt/v5` (HS256), `golang.org/x/crypto/bcrypt`, `golang.org/x/oauth2` + `google`, `google.golang.org/api/idtoken`, `github.com/redis/go-redis/v9` (Lua `NewScript`), `github.com/resend/resend-go/v2`, `github.com/alicebob/miniredis/v2` (session tests).
- **Frontend**: Next.js `16.2.9` App Router + Edge Middleware, React `19.2.4`, Zustand `5.0.14` (`persist`), custom `apiRequest<T>` (`frontend/src/utils/api.ts`).

---

## 4. API Surface & Contracts

All routes mounted under `/api/v1` (`backend/main.go:167, 223`).

| Method | Full Path | Guards | Request Payload | Response |
|---|---|---|---|---|
| `POST` | `/api/v1/auth/register` | Public, CSRF bypassed, **no rate limit** | `{email, password, full_name, turnstile_token?}` | `201 {message}` |
| `POST` | `/api/v1/auth/login` | Public, CSRF bypassed, `RateLimit(10/15m)` | `{email, password, turnstile_token?}` | `200 {user_id, email, full_name, role}` + cookies |
| `POST` | `/api/v1/auth/refresh` | `refresh_token` cookie, CSRF enforced, `RateLimit(60/15m)` | Cookie + `X-CSRF-Token` | `200 {user_id, email, full_name, role}` + rotated cookies |
| `GET` | `/api/v1/auth/google/login` | Public | — | `307` Google OAuth + `oauth_state` cookie |
| `GET` | `/api/v1/auth/google/callback` | `oauth_state` cookie | `?state=&code=` | `307` to frontend role home + auth cookies |
| `POST` | `/api/v1/auth/logout` | Public, CSRF bypassed | `refresh_token` cookie | `200 {message}` + clears cookies |
| `POST` | `/api/v1/auth/logout-all` | `Authenticate` + CSRF | — | `200 {message}` + revokes all user families |
| `GET` | `/api/v1/auth/me` | `Authenticate` | — | `200 UserProfileResponse` (profile + ticket/order stats + upcoming events) |
| `PUT` | `/api/v1/auth/me` | `Authenticate` + CSRF | `{full_name, phone_number, location, bio}` | `200 {message}` |
| `POST` | `/api/v1/auth/forgot-password` | Public, CSRF bypassed, **no rate limit** | `{email}` | `200 {message}` (silent) |
| `POST` | `/api/v1/auth/reset-password` | Public, CSRF bypassed, **no rate limit** | `{token, email, new_password}` | `200 {message}` |
| `POST` | `/api/v1/auth/send-otp` | Public, CSRF bypassed, **no rate limit** | `{email, purpose?}` | `200 {message, otp}` **(SECURITY BUG)** |

---

## 5. Data Model & Storage

### PostgreSQL Tables
- `users`: `id`, `email`, `password_hash`, `auth_provider` (`native`|`google`), `verification_status`, `created_at`, `updated_at`.
- `user_profiles`: `user_id`, `full_name`, `phone_number`, `location`, `bio`, `avatar_pic`, `updated_at`.
- `roles`: `id`, `role_name`. (`role_id = 5` hardcoded as default buyer role in `auth/repository.go:88`.)
- `user_roles`: `user_id`, `role_id`, `event_id` (NULL = platform role, non-NULL = event-scoped role; partial unique indexes per `.agents/01`).
- `permissions` & `role_permissions`: present in schema, not queried by runtime middleware.

### Redis Keys
- `session:{familyID}` (Hash: `user_id`, `secret_hash` SHA-256 hex, `created_at`) — TTL `REFRESH_TOKEN_TTL` (30d absolute, non-sliding).
- `user_sessions:{userID}` (Set of `familyID`) — TTL `REFRESH_TOKEN_TTL`.
- `pwd_reset:{token}` (String: `email`) — TTL `1h`.
- `ratelimit:login:{clientIP}` (`10` per `15m`), `ratelimit:refresh:{clientIP}` (`60` per `15m`).

### Cookie Specification
| Cookie | `Path` | `MaxAge` | `HttpOnly` | `Secure` | `SameSite` |
|---|---|---|---|---|---|
| `access_token` | `/` | `ACCESS_TOKEN_TTL` (15m) | `true` | `!devMode` | `Lax` |
| `refresh_token` | `/api/v1/auth` | `REFRESH_TOKEN_TTL` (30d) | `true` | `!devMode` | `Lax` |
| `csrf_token` | `/` | `REFRESH_TOKEN_TTL` (30d) | `false` | `!devMode` | `Lax` |
| `oauth_state` | `/` | `300s` | `true` | `!devMode` | `Lax` |

---

## 6. Configuration & Environment Variables

- `JWT_SECRET` (fatal in prod if empty; dev fallback `"crowdflow_dev_jwt_secret"`).
- `DEV_MODE` (`"true"` relaxes `Secure` cookie flag & `JWT_SECRET` requirement).
- `ACCESS_TOKEN_TTL` (default `15m`), `REFRESH_TOKEN_TTL` (default `720h`).
- `GOOGLE_CLIENT_ID` (hardcoded fallback in `main.go:119`), `GOOGLE_CLIENT_SECRET`, `GOOGLE_REDIRECT_URI`.
- `FRONTEND_URL` (falls back to request `Origin`, `X-Forwarded-Host`, or `http://localhost:3000`).
- `TURNSTILE_SECRET_KEY`, `TURNSTILE_REQUIRED`.
- `RESEND_API_KEY`, `RESEND_FROM_EMAIL`.

---

## 7. Cross-Feature Correlations

- **Every protected backend package** depends on `middleware.AuthMiddleware` (`Authenticate`, `OptionalAuthenticate`, `RequirePlatformRole`, `RequireEventRole`, `RequireEventOwnership`).
- **Co-Organizer Delegation (`09`)**: `middleware/auth.go:28-43` embeds `eventAccessQuery` joining `organizer_delegations` and `organizer_delegation_events` directly inside `RequireEventOwnership` and `RequireEventRole("Event Organizer")`.
- **Orders & Tickets (`05`, `06`)**: `GET /api/v1/auth/me` joins `orders` (`status='paid'`), `tickets`, and `events` to compute profile summary stats.
- **Admin & Auditor (`10`, `11`)**: Role grants/revocations and user suspensions modify `user_roles`/`users.verification_status` in PostgreSQL, but **do not** invalidate active Redis refresh sessions or 15m JWTs.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **OTP leaked directly in API response and never stored** (`backend/internal/auth/handler.go:548-551`, `service.go:251-269`)
   - **What this is:** Unauthenticated `POST /api/v1/auth/send-otp` endpoint.
   - **Problem:** Returns `"otp": otpCode` in the HTTP 200 JSON body, never persists the OTP in Redis/DB, has no verification endpoint, and has no rate limit.
   - **Fix:** Remove `"otp"` from the response, store hashed OTP in Redis with TTL + attempt counter, add rate limiting, or delete the unused endpoint if superseded by `ticket` OTP.
   - **If we skip it:** Any attacker can bomb arbitrary emails via Resend and read any OTP returned.

2. **Host header / `Origin` poisoning in `resolveFrontendURL`** (`backend/internal/auth/handler.go:121-140, 306, 519`)
   - **What this is:** Helper that builds base URLs for password-reset email links and Google OAuth post-login redirects.
   - **Problem:** When `FRONTEND_URL` is unset, it blindly trusts incoming `Origin` and `X-Forwarded-Host` headers. An attacker sending `Origin: https://evil.com` to `POST /api/v1/auth/forgot-password` causes CrowdFlow to email the victim a reset link pointing to `https://evil.com/forgot-password?token=...`.
   - **Fix:** Require an explicit allowlisted `FRONTEND_URL` env var in production and never construct email links from untrusted request headers.
   - **If we skip it:** Trivial account takeover via password-reset token theft and OAuth open redirects.

3. **Password reset does not revoke active sessions** (`backend/internal/auth/service.go:303-350`)
   - **What this is:** `ResetPassword` updates `password_hash` and deletes `pwd_reset:{token}`.
   - **Problem:** Never calls `s.sessions.RevokeAllForUser(ctx, userID)`. Also hashes with `bcrypt.DefaultCost` (10) instead of cost 12 used in `Register` (`service.go:108`).
   - **Fix:** Call `s.sessions.RevokeAllForUser` after updating the password hash and use cost 12 consistently.
   - **If we skip it:** An attacker with a stolen refresh token keeps access for up to 30 days after the victim resets their password.

4. **Open redirect on `?from=` in login page** (`frontend/src/app/login/page.tsx:35, 73, 108`)
   - **What this is:** Post-login redirect target read from query param.
   - **Problem:** Only rejects `/login` and `/register`; `?from=https://evil.com` or `?from=//evil.com` redirects externally.
   - **Fix:** Require `from.startsWith("/") && !from.startsWith("//") && !from.startsWith("/\\")`.
   - **If we skip it:** Phishing links using CrowdFlow's real login page bounce users to attacker sites.

5. **Edge middleware breaks silent refresh after 15 minutes** (`frontend/src/middleware.ts:23-24, 55-59`)
   - **What this is:** Next.js edge redirect guard for protected routes.
   - **Problem:** `access_token` expires in 15m while `refresh_token` is scoped to `Path=/api/v1/auth`. When a logged-in user reloads `/organizer` or `/profile` after 15m, Next.js middleware sees no `access_token` and forces a redirect to `/login` before `apiRequest` can silently refresh.
   - **Fix:** Either set a lightweight non-sensitive `session_active=1` cookie with `MaxAge=refreshTTL` and `Path=/` for edge middleware gating (letting `AuthGuard` + `apiRequest` perform the real refresh/401 check), or trigger server-side refresh in middleware.
   - **If we skip it:** Every user is kicked back to `/login` every 15 minutes on page navigation/reload, negating the 30-day refresh session architecture.

### Should Fix
6. **Missing rate limits & body caps on auth endpoints** (`auth/handler.go:511-583`): `/register`, `/forgot-password`, `/reset-password`, and `/send-otp` lack both `RateLimit` middleware and `http.MaxBytesReader`.
7. **Turnstile receives Nginx proxy IP** (`auth/handler.go:167, 199`): Passes `r.RemoteAddr` instead of real client IP (`X-Forwarded-For` last hop).
8. **Hardcoded mock credentials in production bundle** (`frontend/src/lib/store/authStore.ts:34-61`): Ships `MOCK_USERS` with plaintext passwords (`password123`, `admin123`) and unused `login()` mock method.
9. **Case-sensitive email lookup & raw DB error leak**: `auth/repository.go:22` (`GetByEmail`) is case-sensitive (`Alice@x.com` ≠ `alice@x.com`); `auth/handler.go:512` returns raw `err.Error()` on profile update.
10. **Unchecked `rand.Read` / Redis errors & nil pointer risk**: `auth/handler.go:54`, `auth/service.go:258, 284, 289, 346` ignore errors; `service.go:130` dereferences `*user.PasswordHash` without nil check.
11. **Dead/broken frontend auth artifacts**: `login/page.tsx:96` & `register/page.tsx:50` call nonexistent `POST /api/v1/auth/google`; `register/page.tsx:34-38` drops `country_code`, `phone_number`, and `turnstile_token`; `verify-email/page.tsx` has static dead buttons; `AuthGuard.tsx:41` calls `logout()` POST instead of `clear_session()` on failed `getMe()`.

### Nice to Have
12. Remove unused `"PROVIDER_MISMATCH: native"` check (`auth/handler.go:291`) and duplicated doc comment (`auth/handler.go:100`).
13. Implement Redis user-revocation blacklist (designed in `.agents/02`) so Admin suspensions and role revocations take effect immediately rather than waiting up to 15m.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** `backend/internal/auth/session_test.go` (strong coverage of Redis refresh-token rotation, reuse detection, and `RevokeAllForUser` using `miniredis`).
- **Missing tests:** Auth handlers/services (login, register, OAuth callback state check, password reset session revocation), `middleware.Authenticate` / `RequireEventOwnership` / `CSRF` / `RateLimit`, and frontend `apiRequest` 401 single-flight retry.
