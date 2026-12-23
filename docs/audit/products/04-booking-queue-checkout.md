# 04. High-Concurrency Booking, Waiting Room & Checkout

**Status:** Partial (Redis seat holds work; waiting room is 100% mocked; GA capacity leaks permanently; checkout drops `hold_token`)  
**Backend:** `backend/internal/booking/*`  
**Frontend:** `frontend/src/app/events/[event_id]/{queue,seats}/*`, `frontend/src/app/(user)/checkout/[event_id]/*`, `frontend/src/components/{booking,seat-selection,waiting-room,checkout}/*`, `frontend/src/lib/api/booking.ts`

---

## 1. Product Overview

Handles live ticket tier availability, interactive seat map rendering, 10-minute temporary Redis seat & General Admission (GA) inventory holds, per-order quantity limits, a virtual waiting room UI, and the checkout review screen that hands off to Midtrans order creation.

---

## 2. How It Works (End-to-End Flows)

```mermaid
sequenceDiagram
    participant B as Buyer Browser
    participant Q as /events/[id]/queue [MOCKED]
    participant S as /events/[id]/seats
    participant BK as /api/v1/booking/*
    participant R as Redis
    participant PG as PostgreSQL
    participant Pay as /api/v1/orders (Domain 05)

    Note over B,Q: Queue page uses mockEvent & client timer only (redirects to hardcoded evt_001)
    B->>S: Open Seat Selection
    S->>BK: GET /events/{id}/seatmap + /ticket-tiers (parallel)
    BK->>PG: Read venue_layouts, seats, event_seats_matrix, ticket_tiers
    BK->>R: MGET lock:event:{id}:seat:* + GET event:ticket_tier:{tid}:capacity
    BK-->>S: Live SeatMap + GA quotas

    B->>S: Pick seats / GA qty -> Click Checkout
    S->>BK: POST /api/v1/booking/holds {event_id, seat_ids? | ticket_tier_id+qty?}
    BK->>PG: Verify IsTierBookable + events.max_tickets_per_order
    BK->>R: SETNX lock:event:{id}:seat:{sid} (10m) OR Lua decrement GA capacity (TTL=0!)
    BK->>R: SET hold:{token} = JSON(HoldRequest) (10m, NO user_id!)
    BK-->>S: 201 {hold_token, expires_at}

    S->>B: Navigate /checkout/{id}?hold_token=...
    B->>BK: GET /api/v1/booking/holds/{token} (rebuild cart + 10m countdown)
    B->>Pay: POST /api/v1/orders {event_id, payment_method, cart_items} [!DROPS hold_token!]
```

### Detailed Mechanics
1. **Virtual Waiting Room (`/events/[event_id]/queue`)**: **Entirely client-side simulated.** Imports `mockEvent` (`queue/page.tsx:27, 43`), initializes `position: 3, total_in_queue: 3200, estimated_wait_seconds: 3`, ticks down 1 position/sec via `useQueueStatus.ts`, and redirects to `/events/${event.event_id}/seats` — which is hardcoded `evt_001_soundscape_festival_2026`, ignoring the actual URL param! No Redis queue, SSE, or WebSocket exists.
2. **Seat Selection (`/events/[event_id]/seats`)**:
   - Restores any active hold from `sessionStorage["crowdflow:hold:{event_id}"]` via `GET /api/v1/booking/holds/{token}`.
   - Checks `useAuthStore.getState().is_authenticated` before calling `POST /api/v1/booking/holds` (otherwise unauthenticated POST hits CSRF `403` before `Authenticate` `401`).
   - Releases prior hold if selection changed, then creates a new hold (seated sends `seat_ids` only; GA sends `ticket_tier_id` + `quantity`).
3. **Backend Hold Creation (`booking/service.go:107-250`)**:
   - Seated: resolves tier per seat from `event_seats_matrix`, checks all tiers are bookable (`status='approved' AND published_at IS NOT NULL AND archived_at IS NULL AND visibility='public' AND sales_start <= now() AND sales_end >= now()`), enforces `events.max_tickets_per_order` across all selected seats (`0` = uncapped).
   - GA: verifies `IsAssignedSeating == false`, checks `IsTierBookable` and `max_tickets_per_order`.
   - Generates 16-byte `crypto/rand` hex `hold_token`, acquires Redis locks/capacity, persists `hold:{token}` JSON with 10m TTL.
4. **Checkout (`/checkout/[event_id]`)**:
   - Loads `hold` from `GET /api/v1/booking/holds/{token}`, runs `useHoldCountdown(hold.expires_at)` synced to `visibilitychange`.
   - Submits `POST /api/v1/orders` **without sending `hold_token`**, disconnecting Redis holds from payment settlement.

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `database/sql` + `pgx/v5`, `github.com/redis/go-redis/v9` (`SetNX`, `MGet`, `TTL`, Lua `NewScript`), `crypto/rand`.
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, Zustand (`useAuthStore`), `sessionStorage`, custom `LayoutPreview` + `HoldTimer` + `CheckoutSummary`.
- **Missing Recommended Stack**: Redis Sorted-Set (`ZSET`) waiting-room token queue + SSE/short-poll admission tokens, and Redis Keyspace Notifications or ZSET-based expiry sweeper for GA reservation reclamation.

---

## 4. API Surface & Contracts

Mounted under `/api/v1` (`backend/main.go:180, 223`).

| Method | Full Path | Guards | Request DTO | Response DTO |
|---|---|---|---|---|
| `GET` | `/api/v1/events/{id}/ticket-tiers` | Public | Path `{id}` | `200 TicketTier[]` (`ticket_tier_id, event_id, name, description, price, quota_remaining`) |
| `GET` | `/api/v1/events/{id}/seatmap` | Public | Path `{id}` | `200 SeatMap` (`layout`, `tiers[]`, `ga_tiers[]`) |
| `POST` | `/api/v1/booking/holds` | `Authenticate` + CSRF | `{event_id, seat_ids?, ticket_tier_id?, quantity?}` | `201 {hold_token, expires_at}` |
| `GET` | `/api/v1/booking/holds/{token}` | `Authenticate` | Path `{token}` | `200 {hold_token, event_id, event_title, items[], expires_at}` |
| `DELETE` | `/api/v1/booking/holds/{token}` | `Authenticate` + CSRF | Path `{token}` | `200 {message: "Hold released"}` |

*Bot Defense Reality:* Neither Turnstile nor PoW nor HTML honeypots (described in `.agents/01`) are wired into booking, seats, or checkout.

---

## 5. Data Model & Storage

### PostgreSQL
- `events`: `status`, `published_at`, `archived_at`, `layout_id`, `max_tickets_per_order` (`0030`, `DEFAULT 10 CHECK >= 0`).
- `ticket_tiers`: `price`, `allocation_limit`, `tickets_sold`, `visibility`, `sales_start`, `sales_end` (`0021` `CHECK sales_end > sales_start`), `color` (`0011`).
- `event_seats_matrix`: `event_id`, `seat_id`, `ticket_tier_id`, `current_state` (`available|sold|held|blocked`).
- `seats` & `venue_layouts`: physical coordinates & JSONB geometry.

### Redis Keys (`booking/repository.go:356-366`)
- `lock:event:{eventID}:seat:{seatID}` → `holdToken`, **TTL `10m`** (`SETNX`, released by Lua `releaseIfMatchScript`).
- `event:ticket_tier:{ticketTierID}:capacity` → remaining GA integer, **TTL `0` (NEVER EXPIRES)**, seeded on first read via `SetNX(allocation_limit - tickets_sold)`, decremented via Lua `decrementIfEnoughScript`.
- `hold:{holdToken}` → JSON `HoldRequest` (missing `user_id`), **TTL `10m`**.

### Browser Storage
- `sessionStorage["crowdflow:hold:{event_id}"]` (`holdStorage.ts:16`).

---

## 6. Configuration & Environment Variables

- **Env vars:** `REDIS_ADDR` (via `main.go`, default `localhost:6379`). No booking-specific env vars.
- **Hardcoded constants:** `holdTTL = 10 * time.Minute` (`booking/service.go:15`); DB timeout `3s`; `FALLBACK_MAX_PER_ORDER = 1` (`seats/page.tsx:58`); `URGENT_THRESHOLD_SECONDS = 60` (`HoldTimer.tsx:17`); queue mock `TICK_INTERVAL_MS = 1000`.

---

## 7. Cross-Feature Correlations

- **Upstream**: Event Management (`02`), Venue Layout Designer (`03`), Organizer Tier/Seating config (`08`).
- **Downstream**: Payments & Midtrans (`05`) — **BROKEN SEAM**: `checkout/[event_id]/page.tsx` calls `POST /api/v1/orders` without passing `hold_token`, so Payment neither verifies the hold nor converts it into sold DB state.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Permanent GA capacity leak on hold expiry** (`backend/internal/booking/repository.go:430-457`, `service.go:15`)
   - **What this is:** GA inventory counter `event:ticket_tier:{id}:capacity`.
   - **Problem:** `AcquireGAHold` decrements a persistent (`TTL=0`) counter, but holds expire after 10m without any callback or sweeper incrementing the counter back. Every abandoned browser tab permanently removes tickets from sale until Redis is flushed.
   - **Fix:** Track active GA holds in a Redis Sorted Set `ga_holds:{tierID}` scored by `expires_at` Unix timestamp; inside a single Lua script on read/acquire, prune expired members (`ZRANGEBYSCORE -inf now`), sum active held quantities, and compare against `allocation_limit - tickets_sold` from Postgres (or run an atomic Lua hold-set model).
   - **If we skip it:** A single bot or normal checkout abandonment permanently sells out GA tiers with zero actual revenue.

2. **Double-release oversell race on GA holds** (`backend/internal/booking/service.go:286-302`)
   - **What this is:** `ReleaseHold` (`DELETE /api/v1/booking/holds/{token}`).
   - **Problem:** Increments `event:ticket_tier:{id}:capacity` *before* deleting `hold:{token}`. Two concurrent `DELETE` calls both read `hold:{token}` and both execute `INCRBY`, inflating capacity above `allocation_limit`.
   - **Fix:** Use `GETDEL hold:{token}` first (atomic consume) so at most one caller can ever release a hold.
   - **If we skip it:** Buyers or attackers can manufacture arbitrary extra GA ticket inventory by sending parallel `DELETE` requests.

3. **`AcquireSeatHolds` never checks PostgreSQL `current_state`** (`backend/internal/booking/repository.go:381-399`)
   - **What this is:** Seated lock acquisition.
   - **Problem:** Only executes Redis `SETNX` without verifying `event_seats_matrix.current_state = 'available'`. A direct API caller can lock seats already marked `'sold'` or `'blocked'`.
   - **Fix:** Filter `ResolveSeatTiers` with `AND current_state = 'available'` and fail with `409 SEAT_UNAVAILABLE` if any requested seat is missing or not available.
   - **If we skip it:** Already-sold or blocked seats can be held and double-booked.

4. **Hold token IDOR — not bound to authenticated user** (`backend/internal/booking/entity.go:83-89`, `service.go:258-302`)
   - **What this is:** `GET` and `DELETE /api/v1/booking/holds/{token}`.
   - **Problem:** `hold:{token}` stores no `user_id` (and the token is exposed in the URL query string `?hold_token=...`). Any authenticated user with a token can view or cancel another buyer's hold.
   - **Fix:** Store `user_id` inside `hold:{token}`, enforce `hold.UserID == claims.UserID` on `GET`/`DELETE`/checkout, and pass `hold_token` via `sessionStorage` instead of URL query params.
   - **If we skip it:** Any leaked token lets another user hijack or cancel an active checkout hold.

5. **Checkout disconnects `hold_token` from order creation** (`frontend/src/app/(user)/checkout/[event_id]/page.tsx:180-232`)
   - **Problem:** Checkout holds seats in Redis for 10m, then submits `POST /api/v1/orders` without `hold_token`.
   - **Fix:** Make `hold_token` mandatory on `POST /api/v1/orders` and resolve items, prices, and seats strictly from the verified hold + database.

### Should Fix
6. **Lua nil crash on Redis key eviction/race** (`booking/repository.go:414-457`): `decrementIfEnoughScript` does `tonumber(redis.call("GET", KEYS[1]))` without nil guard — crashes if evicted between `EXISTS` and `EVAL`.
7. **GA hold ignores `req.EventID` ownership** (`booking/service.go:142-157`): Never checks that `ticket_tier_id` belongs to `req.EventID`.
8. **Outdated `NULL::text AS color` breaks seat tier colors** (`booking/repository.go:150-154`): Migration `0011_seat_tiering.sql` added `ticket_tiers.color`, but the query still hardcodes `NULL::text AS color`.
9. **Waiting room is mocked & hardcodes event ID** (`frontend/src/app/events/[event_id]/queue/page.tsx:27-53`): Always redirects to `evt_001_soundscape_festival_2026/seats` instead of the route's `event_id`; provides zero real burst throttling.
10. **Repository Redis methods ignore request `ctx`**: Uses `context.Background()` instead of `r.Context()`.

### Nice to Have
11. Delete unused `BookingService.SendETicketEmail` (`booking/service.go:26-35`), guard `r.redis.Del` when `len(acquiredKeys) == 0` (`repository.go:388, 392`), and drop redundant `?ticket_category_id=&price=` query params on `/checkout` redirect (`seats/page.tsx:425`).

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/booking/`).
- **Critical missing tests:** Concurrent `CreateHold` contention on same seat/GA tier, double-`DELETE` idempotency, hold expiry capacity reclamation, `max_tickets_per_order` across mixed tiers, and `current_state='sold'` rejection.
