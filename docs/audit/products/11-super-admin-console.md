# 11. Super Admin Console

**Status:** Partial — Core user/role/event management works, **but Admin Payouts conflict dangerously with Auditor Payouts, `/admin/analytics` is 100% fake USD mock data, and Scanners/Alerts are stubbed (`501`/`[]`)**  
**Backend:** `backend/internal/admin/*`, `backend/internal/delegation/handler.go` (admin routes)  
**Frontend:** `frontend/src/app/(console)/admin/*`, `frontend/src/components/admin/*`, `frontend/src/lib/api/admin/*`

---

## 1. Product Overview

Platform-wide governance console restricted to `Super Admin` users. Covers platform dashboard KPIs & analytics chart, event approval/override & ticket tier editing, user verification/suspension & platform/event RBAC role assignment (with Auditor-vs-Organizer SoD enforcement and Co-Organizer delegation oversight), financial transactions & payout settlement, and system notifications/activity logs.

---

## 2. How It Works (End-to-End Flows)

```mermaid
flowchart LR
    UI["/admin/* (AdminDataContext)"] -->|"apiRequest -> /api/v1/admin/*"| AdminV1["adminV1 Sub-Router (Super Admin + CSRF)"]
    AdminV1 --> AdminSvc["admin.AdminService -> PostgresRepository"]
    AdminV1 --> DelSvc["delegation.Handler (users/{id}/delegations)"]
    UI -->|"eventService.ts (also calls /api/v1/events/*)"| EvtV1["apiV1 Event Handler"]
    AdminSvc --> PG[(PostgreSQL: events, users, user_roles, orders, payouts, activity_log)]
    UI -.->|"Mocked tabs: /admin/analytics, scanners, alerts"| Mock["Static Mock Data / alert()"]
```

- **Data Bootstrap (`AdminDataContext.tsx`)**: On mount, loads events, users, verifications, transactions, payouts, activities, and event types — while still seeding `initialScanners` and `initialSecurityAlerts` from `@/lib/mock/admin`!
- **Real vs. Fake UI Surfaces**:
  - **Real**: Dashboard KPI cards & `DashboardAnalyticsChart`, Events list/approve/reject/tier edits, Users list/status/roles/delegations, Finance transactions & payouts (with broken lifecycle — see below), Settings profile editor.
  - **Mocked / Stubbed**: Entire `/admin/analytics` page (hardcoded fake USD figures like `+$1,500,000`, fake `"Neon Nights VIP"`, fake `"Price Cap: 120%"`, static SVG charts, fake report downloads calling `alert()`), Scanners tab (`501 NOT_IMPLEMENTED` on backend, local state + `alert()` on frontend), Security Alerts (`[]` placeholder on backend, mocked on frontend), and `venueSections` (calls nonexistent `PUT /api/v1/admin/events/{id}/venue-sections`).

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http` (`adminV1` sub-router mounted at `/api/v1/admin`), `database/sql` + `pgx/v5`, PostgreSQL `pg_advisory_xact_lock`, `generate_series`, `json_agg`.
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, `AdminDataContext`, `lucide-react`.

---

## 4. API Surface & Contracts

Mounted on `adminV1` → `/api/v1/admin/*` (`backend/main.go:219`). Guard: `Authenticate` + `RequirePlatformRole("Super Admin")` + CSRF on mutations.

| Area | Endpoints | Notes |
|---|---|---|
| **Dashboard** | `GET /dashboard/stats`, `GET /dashboard/analytics?range=7d\|30d\|90d`, `GET /dashboard/alerts`, `GET /dashboard/activities` | `/alerts` always returns `[]`; `/activities` hardcoded `LIMIT 50` |
| **Notifications** | `GET /notifications`, `PUT /notifications/read` | Limit 100 |
| **Events** | `GET /events`, `POST /events/{id}/{approve,reject,status}`, `GET /events/{id}/status-log`, `GET/PUT/DELETE /events/{id}/ticket-tiers[/{tierId}]` | Frontend also calls `/api/v1/events/*` + nonexistent `PUT /admin/events/{id}/venue-sections` |
| **Scanners (Stub)** | `GET /events/{id}/scanners` (`[]`), `POST /events/{id}/scanners` (`501`), `DELETE .../scanners/{scannerId}` (`501`) | Disconnected from real `scanner_devices` table |
| **Finance** | `GET /finance/transactions`, `POST /finance/transactions/{id}/status`, `GET /finance/payouts`, `POST /finance/payouts/{id}/{process,reject}` | `GET /payouts` UNIONs synthetic `PENDING-{eventID}` with real `payouts` |
| **Users & Roles** | `GET /users`, `POST /users/{id}/status`, `POST/DELETE /users/{id}/roles`, `GET /users/verifications`, `POST /users/verifications/{id}/{approve,reject}` | Verifications reads `users.verification_status` (NOT `organizer_applications`) |
| **Delegations** | `GET /users/{id}/delegations`, `DELETE /delegations/{id}` | Registered by `internal/delegation` |

---

## 5. Data Model & Storage

No admin-owned tables. Reads/writes across `events`, `event_status_log`, `event_approval_log`, `event_types`, `venues`, `ticket_tiers`, `orders`, `tickets`, `users`, `user_profiles`, `user_roles`, `roles`, `organizer_delegations`, `organizer_delegation_events`, `payouts`, `activity_log`, `notifications`.

---

## 6. Configuration & Environment Variables

- **Env vars:** None inside `backend/internal/admin/*`.
- **Hardcoded limits/defaults**: `EVENTS_PAGE_SIZE = 20`, `USERS/TRANSACTIONS/PAYOUTS_PAGE_SIZE = 50`; `ListActivities LIMIT 50`; `ListNotifications LIMIT 100`; DB timeouts `3s`/`5s`.

---

## 7. Cross-Feature Correlations

- **Auditor Portal (`10`) & Organizer (`08`)**: Shares `payouts` and `events` — **severe payout state-machine conflict** (see Finding #1). Also `ListVerifications` queries `users.verification_status` with `"Not specified"` placeholders, completely disconnected from `organizer_applications`.
- **Auth (`01`)**: Suspending a user (`POST /admin/users/{id}/status` → `verification_status='rejected'`) **does not** revoke Redis refresh tokens or invalidate 15m JWTs.
- **Co-Organizer Delegation (`09`)**: `checkAuditorOrganizerConflict` properly enforces SoD against `organizer_delegations`; admin oversight routes mounted on `adminV1`.
- **Event & Payment (`02`, `05`)**: Reads `ticket_tiers.tickets_sold` (always `0` because `payment` never writes it) and calls stubbed `PATCH /api/v1/events/{id}/publish`.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Admin Payout lifecycle directly contradicts and bypasses Auditor Payout lifecycle** (`backend/internal/admin/repository.go:1170-1212, 1297-1305`)
   - **What this is:** `ListPayouts`, `mapPayoutStatus`, `settlePayout`, `RejectPayout`.
   - **Problem:**
     - `ListPayouts` calculates `outstanding = SUM(paid net_amount) - SUM(payouts.amount)` — ignoring organizer-borne entertainment tax, ignoring refunds, and subtracting even `rejected`/`failed` payout rows.
     - `mapPayoutStatus` collapses `pending`, `approved`, `on_hold`, `need_revision`, AND `rejected` into `"Pending"`.
     - `settlePayout` updates only `WHERE status = 'failed'` — Super Admin **cannot settle an Auditor-`'approved'` payout**, yet clicking Process on a synthetic `PENDING-{eventID}` row inserts a brand-new `payouts` row directly as `'processed'`, **bypassing Auditor verification, bank check, and checklist completely**!
     - `RejectPayout` writes `'failed'` instead of `'rejected'`.
     - `pg_advisory_xact_lock($1)` uses un-namespaced raw `eventID`, risking collision with any other advisory lock.
   - **Fix:** Remove synthetic `PENDING-{eventID}` bypasses; unify one payout state machine across `organizer`/`auditor`/`admin` (`pending` → auditor `approved` → admin `processed`, or `rejected`/`on_hold`/`need_revision`); use two-arg `pg_advisory_xact_lock(hashtext('payouts'), eventID)`.
   - **If we skip it:** Auditors cannot hand off approved payouts to Admin for disbursement, while Admin can disburse unverified funds with wrong balances.

2. **Suspending a user does not revoke active sessions or block login** (`backend/internal/admin/repository.go:714-725`)
   - **Problem:** Setting status to `"Suspended"` writes `users.verification_status = 'rejected'`, never revokes Redis sessions (`auth.SessionStore.RevokeAllForUser`), and `auth.Login` never checks `verification_status != 'rejected'`.
   - **Fix:** Inject `SessionStore` into `AdminService` to revoke all refresh families on suspension, add a Redis user-blacklist check in `middleware.Authenticate`, and reject suspended users in `auth.Login`.
   - **If we skip it:** "Suspended" accounts continue using the platform unhindered.

3. **`DeleteTicketTier` allows deleting tiers with paid tickets (stale `tickets_sold = 0`)** (`backend/internal/admin/repository.go:83, 219, 697`)
   - **Problem:** Because `payment` never increments `ticket_tiers.tickets_sold`, `DeleteTicketTier`'s guard `AND tickets_sold = 0` passes on every tier, even ones with sold tickets! `GetDashboardStats.TicketsSold` and `ListEvents[].TicketsSold` also read `0` forever.
   - **Fix:** Guard deletion with `NOT EXISTS (SELECT 1 FROM tickets WHERE ticket_tier_id = $1)` (and `NOT EXISTS (SELECT 1 FROM order_items ...)`), and fix `payment` to maintain `tickets_sold`.
   - **If we skip it:** Admins can delete active tiers, breaking FK constraints or orphaning sold tickets.

4. **Last-Super-Admin revocation TOCTOU race** (`backend/internal/admin/repository.go:880-893`)
   - **Problem:** `RevokeUserRole` counts Super Admins and deletes the row without a transaction or lock. Two concurrent revocations can remove the final Super Admin. `GrantUserRole` (`:738-803`) is also non-transactional.
   - **Fix:** Wrap role grant/revoke in a transaction locking `roles`/`user_roles` rows (`FOR UPDATE` or advisory lock) and write `activity_log` inside the same transaction.

### Should Fix
5. **`UpdateTransactionStatus` mutates `orders.status` with no state guards or ticket/refund side effects** (`admin/repository.go:1007-1029`): Non-transactional, ignores `RowsAffected()` (fake order ID returns 200), doesn't issue/revoke tickets or create `refunds` rows.
6. **Entire `/admin/analytics` page is hardcoded fake USD data** (`AnalyticsStatsGrid.tsx:12-14`, `AnalyticsOverviewTab.tsx`, `AnalyticsMarketplaceTab.tsx`, `AnalyticsRegionsTab.tsx`, `AnalyticsView.tsx`): Renders invented `$1.5M+` metrics and fake `"Neon Nights VIP"` resale figures while real IDR analytics exist on `/api/v1/admin/dashboard/analytics`. Wire to real backend endpoints or remove the fake tabs.
7. **Unwired stubs & broken endpoints**: Wire `/admin/events/{id}/scanners` to real `scanner_devices` (or remove stub); remove mock seeds in `AdminDataContext.tsx:5-7, 131-132`; remove nonexistent `PUT /api/v1/admin/events/{id}/venue-sections` call (`admin/eventService.ts:130-135`); connect `ListVerifications` to `organizer_applications` or deprecate it.
8. **`UpdateTicketTiers` non-transactional & drops `color`/`price_cap`** (`admin/repository.go:658-689`).
9. **Raw DB error leakage & uncapped `limit`** (`admin/handler.go:399-564`): Returns `422 VALIDATION_FAILED` with raw `err.Error()` (including SQL errors) on 6 handlers; list endpoints have no max `limit`.

### Nice to Have
10. Map `needs_revision` in `mapEventStatus` (`repository.go:25-39`, currently falls through to `"Draft"`); align `DashboardStats.TotalRevenue` (`net_amount`) vs `PlatformAnalytics.Breakdown.GrossTotal` (`gross_amount`); fix `90d` analytics rolling window (currently 3 calendar months ≈ 62–92 days).

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/admin/`).
- **Critical missing tests:** Unified payout settlement state machine, last-Super-Admin concurrent revocation lock, SoD role conflict with active `organizer_delegations`, user suspension session revocation, and `DeleteTicketTier` protection against sold tickets.
