# 03. Venue Layout Designer & Interactive Seat Mapping

**Status:** Live (scale bottlenecks, sold-seat mutation risk, and delegate/admin repo blocks)  
**Backend:** `backend/internal/venuelayout/*`, `backend/internal/organizer/seating.go`  
**Frontend:** `frontend/src/app/(venue-designer)/venue-designer/*`, `frontend/src/components/venue-editor/*`, `frontend/src/lib/venueLayout/*`, `frontend/src/lib/store/venueEditorStore.ts`, `frontend/src/lib/api/venueLayouts.ts`

---

## 1. Product Overview

Provides an interactive 2D visual seat-map editor where Event Organizers design reusable venue geometries (stages, polygon sections/zones, facilities, blueprints, individual seat coordinates) and then map individual physical seats to event-specific ticket tiers (`event_seats_matrix`).

---

## 2. How It Works (End-to-End Flows)

```mermaid
sequenceDiagram
    participant EO as Organizer Browser
    participant Store as venueEditorStore (Zustand)
    participant VL as /api/v1/venues/{id}/layouts
    participant Org as /api/organizer/events/{id}/seating
    participant PG as PostgreSQL

    EO->>VL: GET /api/v1/venues -> GET /api/v1/venues/{id}/layouts
    EO->>VL: GET /api/v1/layouts/{lid}
    VL-->>Store: LayoutDetail (geometry JSONB + seats[])
    EO->>Store: Edit zones/seats/stage (undo/redo + localStorage v5)
    EO->>Store: Click Save -> auto renumber_seats()
    Store->>VL: PUT /api/v1/venues/{id}/layouts/{lid} (expected_updated_at + seats[])
    VL->>PG: TX: SELECT FOR UPDATE -> check stale -> N+1 upsert/delete seats -> UPDATE geometry
    VL-->>Store: SaveLayoutResponse {layout, seat_id_map} -> reconcileSavedIds()

    Note over EO,PG: Per-Event Tier Assignment (in Event Workspace)
    EO->>Org: PUT /api/v1/events/{id}/layout {layout_id}
    EO->>Org: PUT /api/organizer/events/{id}/seating {assignments: [{seat_ids, ticket_tier_id}]}
    Org->>PG: Validate tiers & seats -> INSERT/UPDATE event_seats_matrix WHERE current_state='available'
```

### Key Mechanics
- **Visibility Scoping**: Layouts are either `public` (reusable across organizers at that venue) or `event_exclusive` (visible only to `owner_user_id`). New layouts from the designer default to `event_exclusive`.
- **Optimistic Locking**: `SaveLayout` compares `expected_updated_at` against `venue_layouts.updated_at` inside a `FOR UPDATE` row lock, returning `409 STALE_LAYOUT` on concurrent edit collision.
- **Seat Identity Reconciliation**: Client assigns temporary keys to newly drawn seats; backend returns `seat_id_map` mapping each client key to its newly inserted DB `seats.id`, which `reconcileSavedIds()` writes back into Zustand.
- **Per-Event Tier Painting**: After binding `events.layout_id`, the organizer paints ticket tiers onto seat IDs via `PUT /api/organizer/events/{id}/seating`. Submission to Auditor (`PATCH /api/organizer/events/{id}/publish`) enforces Gate #4: `untiered_seats == 0`.
- **JSON Import**: `importLayout.ts` defensively parses uploaded layout JSON with allowlisted fields and hard caps (5 MB, 20,000 seats, 500 sections/facilities, 100 tiers, 200 polygon points).

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `database/sql` + `pgx/v5`, `encoding/json` (`json.RawMessage`).
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, Zustand `5.0.14` (`persist` to `localStorage["venue-editor-storage-v5"]`), custom 2D canvas/SVG editor, spatial-hash + union-find auto-numbering (`venueEditorStore.ts`), `lucide-react`.

---

## 4. API Surface & Contracts

| Method | Full Path | Router & Guards | Request DTO | Response DTO |
|---|---|---|---|---|
| `GET` | `/api/v1/venues/{id}/layouts` | `apiV1`: `Authenticate` + `RequirePlatformRole("Event Organizer", "Super Admin")` | Path `{id}` (venue ID) | `200 Layout[]` |
| `POST` | `/api/v1/venues/{id}/layouts` | Same + CSRF | `{name, visibility?}` | `201 Layout` |
| `PUT` | `/api/v1/venues/{id}/layouts/{lid}` | Same + CSRF | `{name, visibility, geometry, expected_updated_at, seats[]}` | `200 {layout: LayoutDetail, seat_id_map}` |
| `GET` | `/api/v1/layouts/{id}` | Same | Path `{id}` (layout ID) | `200 LayoutDetail` |
| `GET` | `/api/organizer/events/{id}/seating` | Root `mux`: `Authenticate` + `Event Organizer` + `RequireEventOwnership` | Path `{id}` (event ID) | `200 {layout_id, tiers[], total_seats, untiered_seats}` |
| `PUT` | `/api/organizer/events/{id}/seating` | Same + CSRF | `{assignments: [{seat_ids[], ticket_tier_id}]}` | `200 {message}` |

---

## 5. Data Model & Storage

- **`venue_layouts`** (`0008_venue_layouts.sql`): `id`, `venue_id` (FK `venues` CASCADE), `name VARCHAR(150)`, `schema_version INT DEFAULT 2` (client writes `3` inside `geometry`), `geometry JSONB NOT NULL DEFAULT '{}'`, `visibility` (`public|event_exclusive`), `owner_user_id` (FK `users` SET NULL), `status` (`draft|published|archived`), `created_at`, `updated_at`. Indexes on `venue_id`, `owner_user_id`, `visibility`.
- **`seats`** (`0008` + `0011_seat_tiering.sql`): `id`, `layout_id` (FK `venue_layouts` CASCADE), `row_number`, `seat_number`, `pos_x REAL`, `pos_y REAL`. (`section_id`, `venue_sections`, and `event_sections` were dropped in `0011`.) Index: `idx_seats_layout(layout_id)`.
- **`events.layout_id`** (`0009_event_layout.sql`): nullable FK → `venue_layouts(id) ON DELETE SET NULL`.
- **`event_seats_matrix`**: `id`, `event_id`, `seat_id`, `ticket_tier_id`, `current_state` (`available|sold|held|blocked`).
- **`ticket_tiers.color`** (`0011`): `VARCHAR(20)`.
- **Browser Storage**: `localStorage["venue-editor-storage-v5"]`.

---

## 6. Configuration & Environment Variables

- **Env vars:** None.
- **Hardcoded backend timeouts/limits**: `3s` (list/get/create), `15s` (`SaveLayout` TX), `4s` (`GetEventSeating`), `8s` (`SeedEventSeating`); `1 MB` body limit on `handleSeedSeating` only (**no body limit** on `venuelayout` handlers).
- **Frontend caps (`importLayout.ts`)**: `MAX_IMPORT_BYTES = 5 MB`, `MAX_SEATS = 20_000`, `MAX_SECTIONS = 500`, `MAX_FACILITIES = 500`, `MAX_TIERS = 100`, `MAX_POLYGON_POINTS = 200`, `COORD_LIMIT = 100_000`, `MAX_STRING = 200`. Undo history: `past` capped at 50 deep clones; `future` uncapped.

---

## 7. Cross-Feature Correlations

- **Event Management (`02`)**: Reads `GET /api/v1/venues`; binds layout via `PUT /api/v1/events/{id}/layout`.
- **Booking & Checkout (`04`)**: `GET /api/v1/events/{id}/seatmap` renders `venue_layouts.geometry`, `seats`, and `event_seats_matrix` live availability.
- **Organizer Console (`08`)**: Changing an event's layout clears `event_seats_matrix`; publishing blocks if `untiered_seats > 0`.
- **Co-Organizer Delegation (`09`)**: Middleware allows delegates and Super Admins, but `seating.go` rejects them at the SQL layer (see Finding #1).

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Sold seats can be silently moved or relabeled on live events** (`backend/internal/venuelayout/repository.go:155-167`, `frontend/src/app/(venue-designer)/venue-designer/edit/page.tsx:113`)
   - **What this is:** Seat diffing inside `SaveLayout` + auto-renumbering on save.
   - **Problem:** `SaveLayout` blocks *deleting* seats referenced by `event_seats_matrix`, yet allows *updating* `row_number`, `seat_number`, `pos_x`, and `pos_y` for already-sold seats. Worse, the editor calls `renumber_seats()` automatically on every save.
   - **Fix:** Either freeze layouts referenced by any published/sold event (require "clone as new version") or reject seat coordinate/label edits when `EXISTS (SELECT 1 FROM event_seats_matrix WHERE seat_id = ... AND current_state <> 'available')`.
   - **If we skip it:** Buyers who purchased Row A Seat 1 can silently have their ticket relabeled to Row B Seat 12 after an organizer tweaks a shared layout.

2. **Severe N+1 inside `FOR UPDATE` transaction breaks on arena-scale venues** (`backend/internal/venuelayout/repository.go:154-199`)
   - **What this is:** `SaveLayout` persists every seat individually inside a 15-second transaction.
   - **Problem:** Executes 1 SQL round trip per upserted seat and 2 round trips per deleted seat (`SELECT EXISTS` + `DELETE`). A 5,000-seat arena runs 5,000+ sequential queries under row locks and times out at 15s.
   - **Fix:** Batch inserts/updates with `unnest(...)` / `COPY` and check referenced deletions with a single `WHERE seat_id = ANY($1)`.
   - **If we skip it:** Medium-to-large venues (the exact 20,000-seat cap the importer advertises) cannot be saved.

3. **Unbounded request body DoS on layout endpoints** (`backend/internal/venuelayout/handler.go:71, 102`, `service.go`)
   - **What this is:** `POST /venues/{id}/layouts` and `PUT /venues/{id}/layouts/{lid}` JSON decoders.
   - **Problem:** No `http.MaxBytesReader` and no cap on `len(req.Seats)` or `len(req.Geometry)`.
   - **Fix:** Wrap `r.Body` with `http.MaxBytesReader(w, r.Body, 5<<20)` and cap `len(req.Seats) <= 20000`.
   - **If we skip it:** One large JSON payload can OOM the Go backend process.

4. **Co-organizer delegates and Super Admins get 500 on Seating endpoints** (`backend/internal/organizer/seating.go:96, 170`)
   - **What this is:** `GetEventSeating` and `SeedEventSeating` repository queries.
   - **Problem:** Route middleware (`RequireEventOwnership`) grants access to active co-organizers and Super Admins, but the SQL hard-filters `WHERE id = $1 AND organizer_id = $2`, failing with HTTP 500.
   - **Fix:** Trust `RequireEventOwnership` (or use `eventAccessQuery`) and remove the duplicate `organizer_id` filter.
   - **If we skip it:** Delegated co-organizers and Super Admins cannot configure seating for any event.

### Should Fix
5. **Super Admin blocked from managing other users' layouts** (`venuelayout/repository.go:138-140`, `service.go:36-41`): Route allows `"Super Admin"`, but repo enforces `owner_user_id == userID` and `canRead` hides other users' `event_exclusive` layouts.
6. **Editor state bleeds across layouts on switch** (`frontend/src/lib/store/venueEditorStore.ts:1278-1281`): `?? state.stage_shape` / `facilities` / `blueprint` retains previous layout's objects when loading a layout without them, contaminating it on next save.
7. **`localStorage` quota & undo memory bloat** (`venueEditorStore.ts:1150-1180, 1292-1308`): Persists full `seats[]` into ~5 MB `localStorage`; stores up to 50 full `JSON.parse(JSON.stringify(...))` snapshots in `past` and unbounded snapshots in `future`.
8. **Validation & error-mapping defects**: No `venue_id > 0`, `Name` length (`VARCHAR(150)`), or duplicate `(row, number)` / `st.Key` validation (`venuelayout/service.go:46-70`); invalid JSON in `geometry` throws 500 on `$3::jsonb` cast (`repository.go:205-208`); `SeedEventSeating` fails with misleading `SEAT_NOT_IN_LAYOUT` if `seat_ids` contains duplicates and doesn't check `pending_review`/`archived_at` (`seating.go:200`); `seating.go:296, 327` leaks raw `err.Error()`.

### Nice to Have
9. Delete dead `jsonbArg()` helper (`venuelayout/repository.go:246-251`), remove `mockVenueEditorData` import from production store (`venueEditorStore.ts:25`), and replace `window.alert()` in `venue-designer/edit/page.tsx:116, 121` with inline notifications.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` backend tests in `venuelayout` or `seating.go`; `0` frontend tests for `mapping.ts` or `importLayout.ts`).
- **Critical missing tests:** Optimistic lock `409 STALE_LAYOUT`, seat-in-use deletion/mutation protection, `seat_id_map` reconciliation, bulk-save latency benchmark for 10,000 seats, and `SeedEventSeating` duplicate/cross-event seat rejection.
