# 02. Event Management & Public Discovery

**Status:** Live (partial gaps — stubbed publish route, nullable-venue scan crash, client-only discovery filtering)  
**Backend:** `backend/internal/event/*` (public + core CRUD), `backend/internal/organizer/*` (real publish/archive/go-live lifecycle)  
**Frontend:** `frontend/src/app/page.tsx`, `frontend/src/app/events/page.tsx`, `frontend/src/app/events/[event_id]/page.tsx`, `frontend/src/components/{event-discovery,event-detail,home-v2,home-v3}/*`, `frontend/src/lib/api/{events,venues}.ts`

---

## 1. Product Overview

Powers public event discovery (homepage hero/trending/upcoming feeds, `/events` catalog with filtering and sorting, `/events/[event_id]` detail page with tier pricing and venue preview) as well as core `/api/v1/events` CRUD, venue/event-type reference lists, and event-to-layout binding.

**Important Architectural Split:** Event lifecycle mutations are split across **two** backend packages:
- `internal/event` (`/api/v1/events/*`): Public catalog, detail view, legacy multipart create/update, layout binding, and a **no-op stub** `PATCH /api/v1/events/{id}/publish`.
- `internal/organizer` (`/api/organizer/events/*`): The real Organizer console event workspace (draft creation, cover upload, venue assignment, 5-gate auditor submission, go-live listing toggle, archiving).

---

## 2. How It Works (End-to-End Flows)

```mermaid
flowchart LR
    Home["/ (Homepage)"] -->|"listEvents(4, upcoming) & (16, trending)"| API["GET /api/v1/events"]
    Catalog["/events (Discovery)"] -->|"listEvents() -> 20 newest only"| API
    Detail["/events/[id]"] -->|"getEvent(id)"| DetailAPI["GET /api/v1/events/{id}"]
    Detail -->|"listTicketTiers(id)"| BookingAPI["GET /api/v1/events/{id}/ticket-tiers"]
    Detail -->|"VenueLayoutPreview"| SeatMapAPI["GET /api/v1/events/{id}/seatmap"]
    API --> PG[(PostgreSQL: events + venues + orders + ticket_tiers)]
    DetailAPI --> PG
    Detail -->|"CTA"| Seats["/events/[id]/seats (or /queue if is_high_demand)"]
```

### 2.1 Public Listing Visibility Rules
An event appears in `GET /api/v1/events` and is publicly readable at `GET /api/v1/events/{id}` ONLY when:
- `events.status = 'approved'`
- `events.published_at IS NOT NULL` (organizer toggled Go Live via `POST /api/organizer/events/{id}/listing`)
- `events.archived_at IS NULL`

For `GET /api/v1/events/{id}`, `OptionalAuthenticate` permits viewing non-public events only if `callerID == evt.OrganizerID` or caller is `Super Admin`.

### 2.2 Homepage & Catalog Data Flows
1. **Homepage (`/`)**: Fires two parallel requests: `listEvents(4, 0, "upcoming")` and `listEvents(16, 0, "trending")`. Backend snaps limits to multiples of 10 (`10` and `20`). Frontend deduplicates upcoming IDs out of trending and slices 4 cards per section.
2. **Discovery (`/events`)**: Calls `listEvents()` with **no query parameters** (receives at most 20 `newest` events). All text search, city, date, price range, availability, sorting, and "Load More" pagination execute strictly client-side on that 20-event array.
3. **Event Creation (`POST /api/v1/events`)**: Enforces 10 MB `MaxBytesReader` → parses `multipart/form-data` (`event_data` JSON + optional `cover_image`) → overrides `organizer_id` from JWT unless caller is `Super Admin` (BOLA defense) → sniffs first 512 bytes via `storage.ValidateImage` → uploads to S3 public bucket `events/covers/{UnixNano}{ext}` → transactional insert into `events` (`status='draft'`) + `user_roles` (`role_id = 3`).

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `database/sql` + `pgx/v5`, `internal/storage` (AWS SDK v2 S3 public bucket with `Cache-Control: public, max-age=31536000`).
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, `lucide-react`, custom Tailwind v4 components (`home-v2`, `home-v3`, `event-discovery`, `event-detail`).

---

## 4. API Surface & Contracts

Mounted under `/api/v1` (`backend/main.go:146, 223`).

| Method | Full Path | Guards | Request / Query | Response DTO |
|---|---|---|---|---|
| `GET` | `/api/v1/events` | `OptionalAuthenticate` | `?limit=&offset=&sort=newest\|upcoming\|trending` (snapped to 10s, max 100) | `200 EventListResponse[]` (or `null`) |
| `GET` | `/api/v1/events/{id}` | `OptionalAuthenticate` | Path `{id}` | `200 EventDetailResponse` (404 if hidden) |
| `POST` | `/api/v1/events` | `Authenticate` + `RequirePlatformRole("Event Organizer")` + CSRF | `multipart/form-data`: `event_data` JSON + `cover_image` | `201 EventDetailResponse` |
| `PUT` | `/api/v1/events/{id}` | `Authenticate` + `RequireEventRole("Event Organizer")` + CSRF | `UpdateEventRequest` | `200 {message}` (`409 EVENT_LOCKED` if `pending_review`) |
| `PUT` | `/api/v1/events/{id}/layout` | `Authenticate` + `RequireEventRole("Event Organizer")` + CSRF | `{layout_id: int \| null}` | `200 {message, event_id, layout_id}` |
| `PATCH` | `/api/v1/events/{id}/publish` | `Authenticate` + `RequireEventRole("Event Organizer")` + CSRF | — | `200 {message, event_id}` **(NO-OP STUB)** |
| `GET` | `/api/v1/venues` | `Authenticate` + `RequirePlatformRole("Event Organizer")` | None (unbounded) | `200 VenueResponse[]` |
| `GET` | `/api/v1/event-types` | `Authenticate` + `RequirePlatformRole("Event Organizer")` | None (unbounded) | `200 EventTypeResponse[]` |

---

## 5. Data Model & Storage

### PostgreSQL Tables & Migrations
- `events`: `id`, `venue_id` (**NULLABLE** since `0015_event_venue_optional.sql`), `organizer_id`, `event_name`, `description`, `event_start`, `event_end`, `entertainment_tax_rate`, `entertainment_tax_passed_to_buyer`, `status` (`draft|pending_review|needs_revision|approved|rejected`), `event_type_id`, `cover_image_url`, `layout_id` (`0009`, `ON DELETE SET NULL`), `archived_at` (`0017`), `published_at` (`0018`), `google_maps_url` (`0029`), `max_tickets_per_order` (`0030`, `DEFAULT 10 CHECK >= 0`), `created_at`, `updated_at`.
- `venues`: `id`, `name`, `address`, `city`, `province`, `postal_code` (`0014`), `total_capacity`.
- `event_types`: `id`, `event_type`.
- `event_documents` (`0016`): `event_id`, `document_type`, `file_path` (private bucket), `status`, `review_notes`, `UNIQUE(event_id, document_type)`.
- `event_status_log` (`0002`): immutable transition audit trail `(event_id, actor_id, from_status, to_status, notes)`.
- **Partial Indexes**: `idx_events_active (organizer_id) WHERE archived_at IS NULL` (`0017`); `idx_events_public_listed (event_start) WHERE published_at IS NOT NULL AND archived_at IS NULL` (`0018`).

### Object Storage
- Public bucket: `events/covers/{UnixNano}{ext}`, cached 1 year (`public, max-age=31536000`).

---

## 6. Configuration & Environment Variables

- Storage: `S3_ENDPOINT`, `S3_PUBLIC_ENDPOINT`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`, `S3_PUBLIC_BUCKET_NAME`, `S3_REGION`, `S3_PUBLIC_BASE_URL`.
- Hardcoded backend constants: `defaultLimit = 20`, `limitStep = 10`, `maxLimit = 100` (`event/handler.go:19-23`); cover upload max `10 MB`; DB timeouts `3s` (read/update) / `5s` (create TX); `role_id = 3` (`event/repository.go:363`).
- Frontend constants: `DEFAULT_MAX_PRICE = 5_000_000`, `SECTION_SIZE = 4`, `TRENDING_FETCH_SIZE = 16`, `visible_count = 6`.

---

## 7. Cross-Feature Correlations

- **Venue Layout Designer (`03`)**: `events.layout_id` binds a `venue_layouts` record for the event's `venue_id`; `GET /api/v1/venues` feeds the designer's venue selector.
- **Booking & Checkout (`04`)**: Event detail page loads tiers and seat map from `booking` (`/api/v1/events/{id}/ticket-tiers` and `/seatmap`). `GetAll`/`GetByID` compute `starting_price` from public active `ticket_tiers` and `recent_sales` from paid `orders` in the last 7 days.
- **Organizer & Auditor (`08`, `10`)**: Real event submission, document upload, approval, revision, go-live, and archiving are handled in `internal/organizer` and `internal/auditor`.
- **Admin Console (`11`)**: `admin/eventService.ts` still calls `GET/PUT /api/v1/events/{id}`, `POST /api/v1/events`, and the stubbed `PATCH /api/v1/events/{id}/publish`.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Nullable `events.venue_id` scanned into non-null Go `int` crashes with 500** (`backend/internal/event/repository.go:108, 195, 291`)
   - **What this is:** Row scanning in `GetAll`, `GetAllAdmin`, and `GetByID`.
   - **Problem:** Migration `0015_event_venue_optional.sql` made `events.venue_id` nullable so organizers can save drafts without a venue. Scanning `NULL` into `int` fails with `sql: Scan error ... converting NULL to int`.
   - **Fix:** Scan `venue_id` into `sql.NullInt64` (and `LEFT JOIN venues`) consistently across all queries.
   - **If we skip it:** Any venue-less draft opened via `/api/v1/events/{id}` (including by Admin Console) returns HTTP 500.

2. **`PATCH /api/v1/events/{id}/publish` is a silent no-op stub** (`backend/internal/event/service.go:80-83`)
   - **What this is:** Legacy publish handler still called by `admin/eventService.ts`.
   - **Problem:** Returns `nil` without executing any SQL; clients receive `200 OK "Event published successfully"` while event status never changes.
   - **Fix:** Either wire it to the real publish/submission state machine or remove the route and update `admin/eventService.ts`.
   - **If we skip it:** Admins and API callers get false-positive publish confirmations.

3. **Changing `venue_id` leaves a stale cross-venue `layout_id`** (`backend/internal/event/repository.go:404-411`)
   - **What this is:** `PUT /api/v1/events/{id}` update query.
   - **Problem:** Updates `venue_id` without clearing `layout_id` or validating that the bound layout belongs to the new venue, violating the venue-match invariant enforced by `SetEventLayout`.
   - **Fix:** Set `layout_id = NULL` (and clear un-sold `event_seats_matrix` rows) whenever `venue_id` changes, or reject venue change when seats are sold.
   - **If we skip it:** Buyers see a seat map belonging to the wrong venue.

### Should Fix
4. **`SetEventLayout` ignores `pending_review` lock and existing sold seats** (`backend/internal/event/repository.go:445-456`): Allows swapping or unbinding a layout mid-review or after tickets are sold.
5. **Co-organizer delegates and Auditors blocked on `GET /api/v1/events/{id}`** (`backend/internal/event/handler.go:275-305`): Checks only `evt.OrganizerID == callerID` or `Super Admin` instead of honoring active `organizer_delegations` or `Auditor` role. Also filters `archived_at IS NULL`, hiding archived events from their owner.
6. **Discovery page truncates catalog to 20 events and has broken filters** (`frontend/src/app/events/page.tsx:86, 101, 182, 235, 249, 274`): Fetches only 20 `newest` events (no server-side search/filter/pagination); hardcodes `badge: "on_sale"` so `"limited"` filter always returns 0; sorts `"Newest"` by `_starts_at`; treats `starting_price: null` as `0`; UTC vs local date mismatch; flashes empty state before initial fetch finishes.
7. **Orphaned S3 covers & unsanitized extension** (`backend/internal/event/handler.go:380, 397`): Uses raw `filepath.Ext(header.Filename)` instead of deriving from sniffed MIME type, and never deletes the uploaded S3 cover if `CreateEvent` fails.
8. **Missing validation & raw error leakage** (`event/service.go:41-64`, `event/handler.go:328, 390, 398`): Does not validate `ends_at > starts_at` or `entertainment_tax_rate` in `[0, 100]`; exposes raw `err.Error()` in responses.
9. **DTO drift breaks virtual queue & event info** (`frontend/src/app/events/[event_id]/page.tsx:114-121`): Reads `is_high_demand` and `important_info` which `EventDetailResponse` never returns.
10. **Query scalability** (`event/repository.go:53-59`): Correlated `MIN(tt.price)` subquery per row + full 7-day `orders` aggregation on every list/detail call; `GET /venues` and `GET /event-types` are unbounded; `GetAll` returns JSON `null` instead of `[]` when empty.

### Nice to Have
11. Remove dead code: `GetAllAdmin` (`event/repository.go:158`), `FlashSaleEvents.tsx` (hardcodes fake 50% discount), `EventSection.tsx`, `HomeFooterV2.tsx`, `EventDiscoveryFooter.tsx`, `ResaleMarketplacePromo.tsx`.
12. Remove surprising `snapLimit`/`snapOffset` rounding to multiples of 10 (`event/handler.go:27-46`).

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/event/`).
- **Critical missing tests:** Nullable `venue_id` scans, visibility rules (draft/archived/unpublished vs owner/delegate/auditor/public), BOLA `organizer_id` override, and server-side discovery pagination/sorting.
