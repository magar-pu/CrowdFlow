# 12. Secondary Ticket Resale Marketplace (Dormant / Feature-Gated)

**Status:** Dormant (UI hidden by Next.js middleware redirect to `/`, **but backend `/api/resale/*` endpoints are STILL LIVE in production** with a hardcoded ownership bypass and unauthenticated PII exposure; no purchase/transfer/escrow/anti-scalping logic exists)  
**Backend:** `backend/internal/resale/*`  
**Frontend:** `frontend/src/app/resale/*`, `frontend/src/components/resale-marketplace/*`, `frontend/src/components/your-ticket/ResellTicketModal.tsx`, `frontend/src/lib/api/resale.ts`, `frontend/src/middleware.ts:30-38`

---

## 1. Product Overview

Intended to be CrowdFlow's controlled official secondary ticket marketplace with anti-scalping price ceilings, automated ticket re-issuance (voiding seller QR and issuing new buyer QR), and buyer wallet payout settlement.

**Current Reality:** Per product decision, the UI was hidden in `frontend/src/middleware.ts:30-38` (`/resale*` → `/`, `/profile/payments*` → `/profile`). However, **only listing CRUD was ever built on the backend**, and its routes remain **live and mounted** in `backend/main.go:265-270`.

---

## 2. How It Works (What Exists vs. What Is Missing)

```mermaid
flowchart LR
    UI["/resale/* (BLOCKED by Next.js middleware -> /)"] -.->|"Bypassed via direct HTTP"| API["/api/resale/* (LIVE on Go root mux!)"]
    API -->|"GET /listings & /listings/{id} (Public)"| PG[(ticket_resale_listings)]
    API -->|"POST/DELETE /listings (Auth + CSRF)"| PG
    Note["MISSING: Buy endpoint, Ownership Transfer, QR Re-issue, Escrow/Wallet, Price Ceiling"]
```

### Implemented vs. Unimplemented Capabilities
| Capability | Status | Details |
|---|---|---|
| List active resale listings & detail | Built (buggy) | `GET /api/resale/listings`, `GET /api/resale/listings/{id}` (public; leaks seller email) |
| Seller's own listings | Built | `GET /api/resale/my-listings` |
| Create / Cancel resale listing | Built (buggy) | `POST /api/resale/listings`, `DELETE /api/resale/listings/{id}` |
| **Buy resale ticket** | **NOT BUILT** | No backend endpoint; `ResaleListingDetail.tsx:130` links to `/checkout/{eventId}?resale={listingId}` which ignores `resale` |
| **Ticket ownership transfer & QR rotation** | **NOT BUILT** | No `buyer_id`/`resale_order_id` update, no `tickets.secret_key` rotation |
| **Anti-scalping price cap** | **NOT BUILT (Inverted!)** | No cap on backend; `ResellTicketModal.tsx:23-26` enforces a **price FLOOR** (`price < originalPrice` rejected!) |
| **Seller wallet / escrow settlement** | **NOT BUILT** | No wallet/escrow tables in PostgreSQL; `/profile/payments` removed |

---

## 3. Tech Stack & Libraries

- **Backend**: Go stdlib `net/http`, `database/sql` + `pgx/v5`, `internal/middleware`, `internal/response`.
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, `lucide-react`, `@/mock/resaleData` (silent fallback on API error/empty).

---

## 4. API Surface & Contracts

Mounted directly on **root `mux`** at `/api/resale/*` (`backend/main.go:265-270`, `resale/handler.go:21-35`).  
*CSRF note:* `middleware/csrf.go:27` contains a **dead bypass** for `/api/v1/resale` — because routes are mounted at `/api/resale/*`, CSRF **is** still enforced on `POST`/`DELETE`.

| Method | Full Path | Guards | Request DTO | Response |
|---|---|---|---|---|
| `GET` | `/api/resale/listings` | Public | `?limit=20&offset=0` | `200 ResaleListingListResponse[]` |
| `GET` | `/api/resale/listings/{id}` | Public | Path `{id}` | `200 ResaleListingDetailResponse` |
| `GET` | `/api/resale/my-listings` | `Authenticate` | — | `200 ResaleListingListResponse[]` |
| `POST` | `/api/resale/listings` | `Authenticate` + CSRF | `{ticket_id, listing_price}` | `201` raw `ResaleListing` *(breaks DTO rule!)* |
| `DELETE` | `/api/resale/listings/{id}` | `Authenticate` + CSRF | Path `{id}` | `200 {message: "Listing cancelled"}` |

---

## 5. Data Model & Storage

Defined in base schema (`backend/db/crowdflow-1782101431-custom.sql`):
- Enum `resale_status`: `'active' | 'sold' | 'expired' | 'cancelled'`.
- Table `ticket_resale_listings`: `id UUID PK`, `ticket_id FK→tickets ON DELETE CASCADE`, `seller_id FK→users`, `buyer_id FK→users NULL`, `original_ticket_price NUMERIC(12,2) NOT NULL`, `listing_price NUMERIC(12,2) NOT NULL`, `resale_order_id FK→orders NULL`, `status resale_status DEFAULT 'active'`, `created_at`, `expires_at`, `updated_at` (trigger `trg_resale_updated_at`).
- Indexes: `idx_resale_active` (partial `WHERE status = 'active'`), `idx_resale_seller(seller_id)`, `idx_resale_ticket_status(ticket_id, status)` (**NON-UNIQUE!**).

---

## 6. Configuration & Environment Variables

- **Env vars:** None.
- **Hardcoded constants**: `listingTTL = 30 * 24 * time.Hour` (`resale/service.go:8`); hardcoded mock ownership bypass UUID `"123e4567-e89b-12d3-a456-426614174001"` (`resale/service.go:69`).

---

## 7. Cross-Feature Correlations

- **Tickets & Orders (`05`, `06`)**: Verifies `tickets.ticket_status = 'issued'`, `orders.status = 'paid'`, and `orders.purchaser_id = sellerID`.
- **Events & Venues (`02`)**: `INNER JOIN venues` breaks on venue-optional/online events (`0015_event_venue_optional.sql`).
- **Pricing & Admin (`05`, `11`)**: `frontend/src/lib/pricing.ts` includes a `2%` resale platform fee; `/admin/analytics` displays fake hardcoded resale metrics.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Dormant backend endpoints remain live in production with hardcoded ownership bypass** (`backend/main.go:265-270`, `backend/internal/resale/service.go:69-71`)
   - **What this is:** `/api/resale/*` route mounting and `CreateListing` ownership check.
   - **Problem:** Hiding `/resale` in Next.js middleware only blocks browser navigation — anyone can call `/api/resale/*` directly. Worse, `service.go:69-71` contains `[MOCK BYPASS]`: `if req.TicketID == "123e4567-e89b-12d3-a456-426614174001" { owned = true }`, bypassing ownership validation completely.
   - **Fix:** Unmount `resaleHandler.RegisterRoutes` in `backend/main.go` (or gate behind an explicit `FEATURE_RESALE_ENABLED=true` flag defaulting to `false`) and delete the mock UUID bypass immediately.
   - **If we skip it:** Attackers can call unfinished, unaudited listing endpoints directly in production.

2. **Unauthenticated PII (seller email) exposure** (`backend/internal/resale/repository.go:41`, `dto.go:108`)
   - **Problem:** `GET /api/resale/listings/{id}` is public and selects `COALESCE(up.full_name, u.email) AS seller_name`, exposing sellers' personal emails to anonymous scrapers whenever `full_name` is null.
   - **Fix:** Fall back to `"Verified Seller"` instead of `u.email`.

3. **Double-listing TOCTOU race condition** (`backend/internal/resale/service.go:78-96`)
   - **Problem:** Non-transactional `IsTicketAlreadyListed` → `Create`, and `idx_resale_ticket_status` is non-unique. Concurrent requests can list the same ticket multiple times simultaneously.
   - **Fix:** Add `CREATE UNIQUE INDEX uq_resale_active_ticket ON ticket_resale_listings (ticket_id) WHERE status = 'active';` and map unique-violation errors to `409 Conflict`.

### Should Fix (Before Ever Re-Enabling Resale)
4. **`original_ticket_price` is always stored as `0.00`** (`resale/service.go:86-97`): Code never looks up the ticket's `unit_price`, leaving `OriginalTicketPrice = 0`.
5. **No anti-scalping price cap or eligibility checks**: Does not block listing already-used/scanned tickets or past events, has no server-side price ceiling (e.g., `<= 1.15 * original_ticket_price`), and `ResellTicketModal.tsx:23-26` inverted the check into a price floor.
6. **Response DTO contract violation** (`resale/handler.go:134`): `POST /api/resale/listings` returns raw `ResaleListing` (`"id"`, `seller_id`, `buyer_id`, `resale_order_id`) instead of a DTO (`"listing_id"`), breaking `ResellTicketModal.tsx:41`.
7. **`INNER JOIN venues` breaks on venue-optional events** (`resale/repository.go:46`): Change to `LEFT JOIN venues`.
8. **Design & build missing settlement lifecycle before re-enabling**: Atomic purchase lock (Redis/DB `FOR UPDATE`), Midtrans resale checkout, atomic ownership transfer + old `secret_key` invalidation + new CSPRNG `secret_key` generation, and compliant escrow/disbursement accounting.

### Nice to Have
9. Clean up dead artifacts: stale `/api/v1/resale` CSRF exemption (`middleware/csrf.go:27`), orphaned `ResellTicketModal.tsx`, misleading `409 Conflict` / `404` error mappings with raw `err.Error()` (`resale/handler.go:70-73, 129-132`), and silent `mockResaleListings` fallback in `app/resale/page.tsx`.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/resale/`).
- **Critical missing tests (if re-enabled):** Ownership enforcement, unique active listing concurrency test, price ceiling validation, atomic buy + ownership transfer + old-QR invalidation, and PII redaction.
