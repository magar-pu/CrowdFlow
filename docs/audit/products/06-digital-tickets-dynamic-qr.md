# 06. Digital Tickets, Dynamic QR & OTP Protection

**Status:** Broken — CRITICAL auth bypasses, free order-completion hole, static QR bug, and doc-vs-code drift  
**Backend:** `backend/internal/ticket/*`  
**Frontend:** `frontend/src/app/[event_slug]/[ticket_id]/page.tsx`, `frontend/src/app/(user)/orders/page.tsx`, `frontend/src/app/(user)/profile/*`, `frontend/src/components/your-ticket/DigitalTicketCard.tsx`, `frontend/src/lib/ticketVault.ts`, `frontend/src/lib/api/tickets.ts`, `frontend/public/sw.js`

---

## 1. Product Overview

Delivers post-purchase E-Tickets to buyers ("My Tickets"), protects ticket viewing behind an email OTP gate, caches ticket metadata and cryptographic secrets in browser IndexedDB for offline venue access ("Dynamic Ticket v2 Vault"), and generates time-based codes intended to prevent screenshot scalping.

---

## 2. How It Works (Actual Code vs. Intended v2 Design)

```mermaid
sequenceDiagram
    participant B as Buyer Browser (DigitalTicketCard)
    participant IDB as IndexedDB (CrowdFlowVaultDB)
    participant T as /api/v1/tickets/* [UNAUTHED!]
    participant PG as PostgreSQL
    participant Mail as Resend Mail

    B->>T: GET /api/v1/my-tickets (Authenticated)
    T-->>B: tickets[]
    B->>IDB: Check tickets_vault[ticketId]
    alt Not Vaulted
        B->>T: POST /api/v1/tickets/{id}/request-otp {email} [NO AUTH, NO CSRF]
        T->>PG: INSERT ticket_access_otps (ignores error!)
        T->>Mail: SendOTP(email, 6-digit code)
        Note over B,T: BUG: Empty input or "123456" skips /verify-otp entirely!
        B->>T: POST /api/v1/tickets/{id}/verify-otp {email, otpCode}
        T-->>B: {verified: true, vaultToken} [vaultToken never checked!]
        B->>T: GET /api/v1/tickets/{id}/vault [NO AUTH! userID=0 bypasses owner check!]
        T-->>B: {secretKey, attendeeFullName, attendeeEmail, ...}
        B->>IDB: Store cryptoKey AND rawSecretKey (plaintext!)
    end
    Note over B: BUG: Computes 300s TOTP text only — QRCodeSVG renders STATIC ticketId UUID!
```

### Doc-vs-Code Drift (`docs/dynamic_ticket_architecture_v2.md` vs Live Code)
| Aspect | `docs/dynamic_ticket_architecture_v2.md` | Actual Code Implementation |
|---|---|---|
| **QR Payload** | Rotating `TKT-ABC\|987654` every 15s | `<QRCodeSVG value={qrToken} />` renders **static `ticketId` UUID** (`setQrToken` is never called!) |
| **TOTP Interval** | 15 seconds | Client & Scanner compute 6-digit HMAC-SHA1 every **300s (5m)**; Scanner allows ±2 steps (**25m window**) |
| **v1 DB Token Endpoint** | Superseded | `GET /api/v1/tickets/{id}/qr` (600s HMAC-SHA256) is mounted **without `authMw`** → always returns `404` and is never called |
| **Secret Key Storage** | Non-extractable `CryptoKey` only (never raw) | `ticketVault.ts:10-12` stores **both `cryptoKey` AND plaintext `rawSecretKey`** in IndexedDB |
| **Self-Destruct** | Automatic post-event wipe | Checks local device `Date.now() > eventEndTime` (bypassable by changing phone clock) and reads `events.event_end`, ignoring `events.end_time` added by `0014` |
| **Endpoints** | `/api/ticket/{id}`, `/api/validate-ticket` | `/api/v1/tickets/{id}/{qr,vault,request-otp,verify-otp}`, `/api/v1/scanner/checkin/{eventId}` |

---

## 3. Tech Stack & Libraries

- **Backend**: Go stdlib `crypto/hmac`, `crypto/sha256`, `crypto/rand`, `math/big`, `database/sql` + `pgx/v5`, `internal/mail`.
- **Frontend**: `qrcode.react` (`QRCodeSVG`), Web Crypto API (`window.crypto.subtle`), raw IndexedDB API (`CrowdFlowVaultDB`), Service Worker (`frontend/public/sw.js`).

---

## 4. API Surface & Contracts

Mounted under `/api/v1` (`backend/main.go:187, 223`).

| Method | Full Path | Guards | Request DTO | Response DTO |
|---|---|---|---|---|
| `GET` | `/api/v1/my-tickets` | `Authenticate` | — | `200 {tickets: Ticket[], count}` |
| `GET` | `/api/v1/tickets/{ticketId}/qr` | **NONE** (broken: `userID=0` → always 404) | Path `{ticketId}` | `TicketQRResponse` |
| `POST` | `/api/v1/tickets/{ticketId}/request-otp` | **NONE** + **CSRF bypassed** | `{email}` | `200 {message}` |
| `POST` | `/api/v1/tickets/{ticketId}/verify-otp` | **NONE** + **CSRF bypassed** | `{email, otpCode}` | `200 {verified, vaultToken, message}` |
| `GET` | `/api/v1/tickets/{ticketId}/vault` | **NONE** | Path `{ticketId}` | `200 TicketVaultResponse` (leaks `secretKey` + PII!) |
| `POST` | `/api/v1/orders/complete-payment` | `Authenticate` (**NO role/owner check!**) | `{orderId}` | `200 {orderId, status: "PAID", ticketsCount, message}` |

---

## 5. Data Model & Storage

- **`0011_qr_ticket_tokens.sql`**: extends `ticket_status` enum (`ready`, `refunded`, `expired`); creates `order_items`, `ticket_tokens` (`secure_token UNIQUE`, `time_window`, `is_current`), `ticket_qr_history` (`reason DEFAULT 'rotation_10m'`).
- **`0014_dynamic_ticket_v2.sql`** (also duplicated in `postgres.go:EnsureSchema`): adds `tickets.secret_key VARCHAR(255)`, `events.end_time TIMESTAMPTZ`, creates `ticket_access_otps` (`ticket_id`, `email`, `otp_code`, `expires_at`, `is_verified`).
- **Browser Storage**: IndexedDB `CrowdFlowVaultDB` v1 store `tickets_vault`; Cache API `crowdflow-ticket-v1` & `crowdflow-v2-cache` (`sw.js`).
- **Redis**: Not used.

---

## 6. Configuration & Environment Variables

- **Env vars:** None.
- **Hardcoded constants**:
  - `TimeWindowSeconds = 600`, `HMACSecretKey = "crowdflow_dynamic_qr_secret_key_2026"` (`ticket/repository.go:16-17`).
  - OTP TTL = `10m` (`repository.go:392`); fallback OTP = `"123456"` (`repository.go:386`, `DigitalTicketCard.tsx:183, 197`).
  - Hardcoded personal fallback email = `"dragonvenomid15@gmail.com"` (`ticket/handler.go:93, 128`, `DigitalTicketCard.tsx:108, 252`).
  - Client TOTP interval = `300s` (`ticketVault.ts:85`).

---

## 7. Cross-Feature Correlations

- **Payments (`05`)**: Reads `tickets` created by Midtrans webhook — AND undermines Domain 05 by exposing `POST /api/v1/orders/complete-payment`.
- **Gate Scanner (`07`)**: Scanner accepts `ticketId|totp` (HMAC-SHA1 300s ±2), v1 `ticket_tokens` (600s), AND plain `tickets.id::text` — which is the ONLY reason the static QR currently scans! Also `deriveDefaultSecret` diverges between `ticketVault.ts:43-45` (replaces non-Base32 with `"A"`) and `scanner/repository.go:118-130` (strips them).
- **Resale (`12`)**: `components/your-ticket/ResellTicketModal.tsx` calls `POST /api/resale/listings` (currently orphaned UI).

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Any authenticated user can mark any order `PAID` for free** (`backend/internal/ticket/handler.go:26, 156-170`, `repository.go:296-369`)
   - **What this is:** `POST /api/v1/orders/complete-payment`.
   - **Problem:** Only checks `Authenticate` (no Super Admin check, no Midtrans verification, no ownership check). Also copies the same broken 1-ticket arbitrary-tier insertion bug from `payment/repository.go`.
   - **Fix:** Delete this endpoint completely (payment settlement must occur exclusively through verified Midtrans webhooks in `internal/payment`).
   - **If we skip it:** Every user on the platform gets unlimited free tickets for every event.

2. **Unauthenticated `/vault` dumps `secretKey` and attendee PII** (`backend/internal/ticket/handler.go:25, 140-154`, `repository.go:460-499`)
   - **What this is:** `GET /api/v1/tickets/{ticketId}/vault`.
   - **Problem:** Mounted without `authMw` and never validates `vaultToken`. Unauthenticated requests pass `userID = 0`, matching SQL `AND ($2 = 0 OR o.purchaser_id = $2)`, returning the TOTP `secretKey` and attendee PII for any ticket or order UUID.
   - **Fix:** Require `Authenticate`, enforce `o.purchaser_id = $2` unconditionally, and require a cryptographically random server-stored `vaultToken` (short-lived, single-use in Redis/DB) issued by `VerifyOTP`.
   - **If we skip it:** Anyone knowing or guessing a ticket/order UUID can clone any attendee's TOTP secret permanently.

3. **OTP verification is trivially bypassed on both backend and frontend** (`ticket/handler.go:23-24, 80-138`, `repository.go:365-456`, `DigitalTicketCard.tsx:183, 197`)
   - **Problem:** `request-otp`/`verify-otp` have no `authMw`, bypass CSRF, accept arbitrary attacker-supplied `req.Email` (sending the victim's OTP to the attacker), have zero brute-force rate limiting on 6-digit codes, log raw OTPs to stdout (`repository.go:400`), auto-create tickets for *unpaid* orders (`repository.go:365-374`), issue a predictable unverified `vaultToken`, and the frontend skips `/verify-otp` altogether when the user submits `""` or `"123456"`.
   - **Fix:** Mount `Authenticate`, send OTP strictly to the authenticated purchaser's verified DB email, remove `"123456"` / `"dragonvenomid15@gmail.com"` / auto-ticket-creation backdoors, add Redis rate limit (5 attempts / 15m), and store/validate random `vaultToken`s.
   - **If we skip it:** OTP protection provides zero security.

4. **Dynamic QR code is actually static** (`frontend/src/components/your-ticket/DigitalTicketCard.tsx:41-44, 487`)
   - **Problem:** `setQrToken` is never called anywhere; `<QRCodeSVG value={qrToken} />` encodes the raw static `ticketId` UUID forever. `totpCode` is only shown as human-readable text below the QR.
   - **Fix:** Bind QR value directly to `` `${ticket.id}|${totpCode}` `` (and tighten interval to 30s–60s once scanner static-UUID fallback is removed).
   - **If we skip it:** Screenshot scalping works 100% — the core anti-fraud claim of CrowdFlow is non-functional.

5. **Plaintext `rawSecretKey` persisted in IndexedDB** (`frontend/src/lib/ticketVault.ts:10-12`, `DigitalTicketCard.tsx:218-221, 270-273`)
   - **Problem:** Stores raw Base32 secret alongside the non-extractable `CryptoKey`, allowing any XSS script or DevTools inspection to extract and clone the ticket permanently.
   - **Fix:** Store ONLY the non-extractable `CryptoKey` object in IndexedDB (supported natively by structured clone) and delete `rawSecretKey` from the schema.
   - **If we skip it:** Compromised browser sessions can export and resell permanent TOTP generators.

### Should Fix
6. **`GET /api/v1/tickets/{ticketId}/qr` always 404s** (`ticket/handler.go:22, 57-76`): Missing `authMw` causes `userID=0` to fail `o.purchaser_id = 0`; either protect and wire or remove the dead v1 DB token subsystem (`ticket_tokens` also grows unbounded without cleanup).
7. **Hardcoded secrets & panics**: `HMACSecretKey = "crowdflow_dynamic_qr_secret_key_2026"` (`repository.go:17`); `ticketID[:8]` panics if `< 8` chars (`repository.go:67`); `GetTicketVaultData` updates `tickets` using path `ticketID` instead of `resp.TicketID` (`repository.go:494`), failing silently when called with `order_id`; swallowed SQL errors in `RequestTicketOTP` and `GetOrCreateDynamicToken`.
8. **Hardcoded mock fallbacks in ticket pages** (`[event_slug]/[ticket_id]/page.tsx:26-44`, `orders/[order_id]/page.tsx:55`): Pre-fills `"a04bb786-..."` / `"super-admin@crowdflow.my.id"` / `"Gelora Bung Karno Stadium"` and falls back to `tickets[0]` when ID doesn't match.

### Nice to Have
9. Exclude `/api/*` in `frontend/public/sw.js` and stop caching `window.location.href` before OTP verification. Align `events.end_time` vs `events.event_end` column usage.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/ticket/`).
- **Critical missing tests:** Owner-only vault/OTP authorization, brute-force OTP lockout, `vaultToken` single-use verification, `ticketId|totp` round-trip compatibility between `ticketVault.ts` and `scanner/repository.go`, and non-extractable `CryptoKey` persistence.
