# CrowdFlow — Full System & Product Engineering Audit

**Audit Date:** 2026-12-23  
**Audited Commit:** `4ed2b3be`  
**Audit Method:** Full static & architectural verification across all 15 Go backend domain packages, Next.js 16 App Router frontend, Nginx proxy, Docker Compose, SQL migrations (`0001`–`0031`), and Graphify structural knowledge graph (4,501 nodes, 12,329 edges, 167 communities).

---

## Executive Verdict

**Verdict: Do NOT launch public ticket sales or financial payouts until Critical (Must Fix) items are resolved.**

CrowdFlow has a clean, modular Go + Next.js monorepo architecture with well-designed foundations in several subsystems (rotating Redis refresh-token families, dual-bucket S3/R2 presigned documents, co-organizer delegation middleware, and an idempotent filename-keyed SQL migration ledger). However, the platform currently suffers from **severe security bypasses, broken commerce/inventory coupling, financial reconciliation drift across portals, and near-zero automated test coverage** (2 Go unit test files, 0 frontend tests).

### Top 10 Platform-Blocking Findings (Must Fix Before Production Traffic)

| # | Severity | Domain | Issue | Evidence |
|---|---|---|---|---|
| 1 | **CRITICAL** | Payments | **Client-controlled ticket pricing** (`unit_face_value` & `quantity` trusted from browser JSON) + **zero Midtrans webhook `signature_key` verification** | `backend/internal/payment/service.go:88-96, 205-232` |
| 2 | **CRITICAL** | Tickets | **Arbitrary free order completion** (`POST /api/v1/orders/complete-payment` marks any `orderId` as `PAID` for any logged-in user) + **unauthenticated `/vault` secret key & PII dump** | `backend/internal/ticket/handler.go:25-26, 140-170` |
| 3 | **CRITICAL** | Scanner | **Zero authentication/authorization on all 22 scanner routes** (anyone can read plaintext device tokens, delete gates/devices, or check in tickets) + hardcoded `CF-SCAN-ADMIN123` & TOTP `"123456"` backdoors | `backend/internal/scanner/handler.go:23-61`, `service.go:52-62`, `repository.go:175` |
| 4 | **CRITICAL** | Booking / Payments | **Broken commerce pipeline**: Checkout drops `hold_token`; Payment never marks seats `sold`, never updates `tickets_sold`, always issues **1 ticket** on an arbitrary tier; GA holds permanently leak Redis capacity on 10m TTL expiry; double-`DELETE` oversells GA | `backend/internal/booking/repository.go:430-457`, `booking/service.go:286-302`, `payment/repository.go:45-68` |
| 5 | **CRITICAL** | Auth | **OTP leaked in HTTP 200 JSON** (`POST /api/v1/auth/send-otp`), **Origin/Host header poisoning** on password reset links, and **Turnstile silently bypassed** by hardcoded test secret / `"1x000000"` prefix | `backend/internal/auth/handler.go:121-140, 548-551`, `backend/pkg/turnstile/turnstile.go:22-45` |
| 6 | **CRITICAL** | Tickets | **Dynamic QR is actually static** (`setQrToken` never called; `<QRCodeSVG>` renders static `ticketId` UUID, which scanner accepts via `t.id::text = $1`); `rawSecretKey` persisted in plaintext in IndexedDB | `frontend/src/components/your-ticket/DigitalTicketCard.tsx:41-44, 487`, `frontend/src/lib/ticketVault.ts:10-12` |
| 7 | **CRITICAL** | Organizer | **Complete 5-gate publish bypass** via `POST /api/organizer/events` with `"status":"pending_review"` + **payout double-withdrawal race** (no `FOR UPDATE`, ignores `approved`/`on_hold`/`need_revision` & refunds) | `backend/internal/organizer/repository.go:1965-1968, 1750-1787` |
| 8 | **CRITICAL** | Admin / Auditor | **Conflicting payout lifecycles**: Admin can settle synthetic `PENDING-{eventID}` payouts straight to `processed` (bypassing Auditor), cannot settle Auditor-`approved` payouts, and Auditor lacks state guards/`FOR UPDATE` on payout decisions | `backend/internal/admin/repository.go:1170-1305`, `backend/internal/auditor/repository.go:2505-2745` |
| 9 | **CRITICAL** | Delegation / Organizer | **Co-organizer management broken in 21+ endpoints**: `middleware.RequireEventOwnership` allows delegates, but `organizer/repository.go` & `seating.go` hard-filter `AND e.organizer_id = $1` | `backend/internal/middleware/auth.go:28-43`, `backend/internal/organizer/seating.go:96,170` |
| 10 | **CRITICAL** | Resale | **Feature-gated UI only — backend `/api/resale/*` is still live** with a hardcoded ownership bypass UUID (`123e4567-...`) and unauthenticated seller email exposure | `backend/main.go:265-270`, `backend/internal/resale/service.go:69-71`, `repository.go:41` |

---

## Documentation Directory

### System & Backend Foundation
- **[00. System Architecture, Infrastructure & Backend Core](./00-system-architecture-and-backend.md)** — Monorepo topology, Docker/Nginx gateway, Go `net/http` routing split, middleware & CSRF, PostgreSQL/Redis/S3/Resend layers, Next.js edge & `apiRequest`, CI/CD, env matrix, and doc-vs-code drift.

### Per-Product Engineering Audits

| # | Product Document | Status | Backend Package(s) | Primary Portals / Routes |
|---|---|---|---|---|
| 01 | [Authentication, Identity, Sessions & RBAC](./products/01-auth-identity-rbac.md) | Live (hardening needed) | `internal/auth`, `internal/middleware` | `/login`, `/register`, `/forgot-password`, `/verify-email` |
| 02 | [Event Management & Public Discovery](./products/02-event-management-discovery.md) | Live (partial gaps) | `internal/event` | `/`, `/events`, `/events/[event_id]` |
| 03 | [Venue Layout Designer & Interactive Seat Mapping](./products/03-venue-layout-designer.md) | Live (scale/lock risks) | `internal/venuelayout`, `internal/organizer/seating.go` | `/venue-designer`, `/venue-designer/edit` |
| 04 | [High-Concurrency Booking, Waiting Room & Checkout](./products/04-booking-queue-checkout.md) | Partial (queue mocked; leaks) | `internal/booking` | `/events/[id]/queue`, `/events/[id]/seats`, `/checkout/[id]` |
| 05 | [Payments, Orders & Midtrans Settlement](./products/05-payments-orders-midtrans.md) | Broken (critical flaws) | `internal/payment` | `/checkout/[id]`, `/orders`, `/orders/[order_id]` |
| 06 | [Digital Tickets, Dynamic QR & OTP Protection](./products/06-digital-tickets-dynamic-qr.md) | Broken (static QR; unauthed) | `internal/ticket` | `/[event_slug]/[ticket_id]`, `/orders`, `/profile` |
| 07 | [Gate Scanner & Check-In System](./products/07-gate-scanner-checkin.md) | Broken (zero auth; backdoors) | `internal/scanner`, `internal/organizer` | `/scanner/[eventId]`, `/organizer/events/[id]` |
| 08 | [Organizer Onboarding, Console, Payouts & Bank Accounts](./products/08-organizer-console-payouts-bank.md) | Live (gate/payout races) | `internal/organizer`, `internal/bankaccount` | `/business`, `/organizer/*`, `/profile` |
| 09 | [Co-Organizer Delegation & Scoped Event Access](./products/09-co-organizer-delegation.md) | Partial (repo mismatch) | `internal/delegation`, `internal/middleware` | `/organizer/co-organizers`, `/admin/users` |
| 10 | [Compliance & Auditor Portal](./products/10-auditor-compliance-portal.md) | Live (versioning/payout bugs) | `internal/auditor` | `/auditor/*` |
| 11 | [Super Admin Console](./products/11-super-admin-console.md) | Partial (mocked analytics) | `internal/admin` | `/admin/*` |
| 12 | [Secondary Ticket Resale Marketplace](./products/12-resale-marketplace.md) | Dormant (UI hidden; API live) | `internal/resale` | `/resale/*` (redirected), `/api/resale/*` |

---

## Cross-Product Correlation Map

```text
+----------------------------------------------------------------------------------+
|                       CROWDFLOW PRODUCT CORRELATION MAP                          |
+----------------------------------------------------------------------------------+
|                                                                                  |
|  [01 Auth & RBAC] ---------> Guards ALL portals (JWT + Redis Sessions + CSRF)    |
|         |                                                                        |
|         +--> [08 Organizer Onboarding & Console] <---> [09 Co-Org Delegation]    |
|         |            |              ^                          |                 |
|         |            | KYB + Event  | Review/Revisions         | Scoped access   |
|         |            v              |                          v                 |
|         |    [10 Auditor Portal] <--+----------------> [11 Super Admin Console]  |
|         |            |                                         |                 |
|         |            | Approve Event / Payout                  | Override / Roles|
|         |            v                                         v                 |
|         |    [02 Event Discovery] <------- [03 Venue Layout Designer]            |
|         |            |                              |                            |
|         |            | Select Event                 | geometry + seats + tiers   |
|         |            v                              v                            |
|         |    [04 Booking, Queue & Checkout]  (Redis locks; !drops hold_token!)   |
|         |            |                                                           |
|         |            | Create Order (POST /api/v1/orders)                        |
|         |            v                                                           |
|         |    [05 Payments & Midtrans] ---> [12 Resale Marketplace (DORMANT)]     |
|         |            |                                                           |
|         |            | Issue Ticket (1 row bug)                                  |
|         |            v                                                           |
|         +--> [06 Digital Tickets & QR] ---> [07 Gate Scanner & Check-In]         |
|                                                                                  |
+----------------------------------------------------------------------------------+
```

### Shared State Coupling Summary

| Shared Resource | Writers | Readers | Known Drift / Conflict |
|---|---|---|---|
| `events` | `event`, `organizer`, `auditor`, `admin` | All 12 products | `venue_id` nullable (`0015`) crashes `event` scan; `end_time` (`0014`) vs `event_end` |
| `ticket_tiers` | `organizer`, `admin` | `event`, `booking`, `payment`, `auditor` | `tickets_sold` never incremented by `payment`/`ticket` — breaks `auditor` & `admin` |
| `event_seats_matrix` | `organizer/seating.go` | `booking`, `auditor`, `ticket` | `payment` never transitions `available` → `sold`; `booking` never checks `current_state` |
| `orders` | `payment`, `ticket`, `admin` | `organizer`, `auditor`, `admin`, `auth`, `resale` | `payment` sets fees=0 vs frontend 4%+PPN; `ticket/complete-payment` bypasses Midtrans |
| `tickets` | `payment`, `ticket`, `scanner`, `organizer` | `ticket`, `scanner`, `organizer`, `resale`, `admin` | `secret_key` set to `md5` by `payment` vs Base32 expected by TOTP |
| `payouts` | `organizer`, `auditor`, `admin` | `organizer`, `auditor`, `admin` | `organizer` & `admin` ignore `0023` enum statuses (`approved`, `on_hold`, `need_revision`) |
| `organizer_documents` | `organizer`, `auditor` | `organizer`, `auditor` | `auditor` omits `is_current = TRUE` filter (`0026`); `UpdateApplication` breaks unique index |
| `user_roles` | `auth`, `event`, `auditor`, `admin` | `middleware`, `delegation`, `admin` | `auditor.ApproveOrganizer` deletes ALL platform roles before granting `Event Organizer` |
| `Redis` | `auth`, `middleware/ratelimit`, `booking` | `auth`, `middleware/ratelimit`, `booking` | `payment` never touches Redis; `admin` suspension never revokes Redis sessions |
| `S3 / R2` | `event`, `organizer` | `organizer`, `auditor`, browsers | Public bucket (`events/covers/*`) vs Private bucket (`organizers/documents/*`, `events/*/documents/*`) |

---

## Documentation Drift Notice

Several pre-existing repository docs **do not reflect the live codebase** and should be treated as historical/aspirational only:
- `docs/frontend-architecture.md` — describes Axios, TanStack Query, Framer Motion, Recharts, shadcn/ui, and `src/features/` (none exist; actual stack is Next.js 16, React 19, native `fetch` via `apiRequest<T>`, Zustand 5, React Hook Form + Zod 4, Tailwind CSS 4).
- `docs/PORTAL_ROUTING_STRUCTURE.md` — describes Laravel `resources/views`, `/user/*`, `/super-admin/*` routes.
- `docs/dynamic_ticket_architecture_v2.md` — describes 15-second rotating TOTP QR codes and `/api/validate-ticket`; actual code renders a static UUID QR and uses 300s TOTP text / 600s DB tokens.
- `docs/EO_Scanner_System.json` — lists mismatched scanner endpoints (`/api/scanner/live` does not exist).
- `docs/AUDITOR_FEATURES2.md` — lists export, risk scoring, and chargeback features not yet implemented.
- `.agents/01_instructions_and_safeguards.md` & `.agents/02_code_security_and_scalability.md` — describe PoW puzzles, checkout honeypots, ECDSA/Ed25519 offline QR, and Redis JWT blacklisting that are not implemented in code.
