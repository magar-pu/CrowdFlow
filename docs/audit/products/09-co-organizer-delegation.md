# 09. Co-Organizer Delegation & Scoped Event Access

**Status:** Partial — Delegation service & middleware are well-designed and unit-tested, **but 21+ `organizer/repository.go` methods break delegates with redundant `organizer_id` SQL filters**  
**Backend:** `backend/internal/delegation/*` (incl. `service_test.go`), `backend/internal/middleware/auth.go`  
**Frontend:** `frontend/src/app/(console)/organizer/co-organizers/*`, `frontend/src/lib/api/delegations.ts`, `frontend/src/lib/api/admin/delegationService.ts`

---

## 1. Product Overview

Enables a verified Event Organizer (Owner) to delegate operational event-management access to another verified Event Organizer (Delegate) either across the owner's entire portfolio (`scope='all'`, including future events) or restricted to specific named events (`scope='specific'`). Supports both owner-initiated direct grants (immediately `active`) and delegate-initiated access requests (`pending` → owner `approve`/`decline`), with Super Admin visibility and forced revocation, while keeping financial payouts strictly restricted to `events.organizer_id`.

---

## 2. How It Works (End-to-End Flows)

```mermaid
stateDiagram-v2
    [*] --> active: Owner Invite (POST /api/organizer/delegations)
    [*] --> pending: Delegate Request (POST /api/organizer/delegations/request)
    pending --> active: Owner Approve
    pending --> declined: Owner Decline
    pending --> revoked: Owner / Admin Revoke
    active --> revoked: Owner / Admin Revoke
    declined --> active: Owner Re-Invite (ON CONFLICT upsert)
    revoked --> active: Owner Re-Invite (ON CONFLICT upsert)
    declined --> pending: Delegate Re-Request
    revoked --> pending: Delegate Re-Request
```

### Runtime Authorization Enforcement (`backend/internal/middleware/auth.go:28-43, 250-256, 309-319`)
`RequireEventOwnership` and `RequireEventRole("Event Organizer")` evaluate `eventAccessQuery` in a single round trip:
```sql
SELECT EXISTS (
    SELECT 1 FROM events WHERE id = $1 AND organizer_id = $2
    UNION ALL
    SELECT 1
      FROM organizer_delegations d
      JOIN events e ON e.id = $1
     WHERE d.delegate_id = $2
       AND d.status = 'active'
       AND (
            (d.scope = 'all'      AND d.owner_id = e.organizer_id)
         OR (d.scope = 'specific' AND EXISTS (
               SELECT 1 FROM organizer_delegation_events de
                WHERE de.delegation_id = d.id AND de.event_id = e.id))
       )
)
```
- **Platform Gate (D1-A)**: All `/api/organizer/*` endpoints still require platform role `"Event Organizer"` (verified organizer).
- **Separation of Duties (SoD)**: Both `delegation` (on Invite/Request/EditScope) and `admin` (`checkAuditorOrganizerConflict` at `admin/repository.go:810-835`) block a user from simultaneously acting as event-scoped `Auditor` and active co-organizer on covered events.
- **Payout Isolation (D4)**: `POST /api/organizer/payout-request` checks `events.organizer_id == callerID` directly — delegates cannot request payouts.

---

## 3. Tech Stack & Libraries

- **Backend**: Go stdlib `net/http`, `database/sql` + `pgx/v5`, `testing` with in-memory `fakeRepo` (`delegation/service_test.go`).
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, `CoOrganizersView.tsx` (two tabs: "My co-organizers" / "Delegated to me"), `delegations.ts`, `admin/delegationService.ts`.

---

## 4. API Surface & Contracts

### Organizer Console Routes (root `mux`, `backend/main.go:234`; Guard: `Authenticate` + `RequirePlatformRole("Event Organizer")` + CSRF)
| Method | Full Path | Request DTO | Response |
|---|---|---|---|
| `GET` | `/api/organizer/delegations` | — | `200 delegationDTO[]` (owned/granted) |
| `POST` | `/api/organizer/delegations` | `{delegate_id?, delegate_email?, scope, event_ids[], note?}` | `201 delegationDTO` (`active`) |
| `GET` | `/api/organizer/delegations/received` | — | `200 delegationDTO[]` |
| `POST` | `/api/organizer/delegations/request` | `{owner_id?, owner_email?, scope, event_ids[], note?}` | `201 delegationDTO` (`pending`) |
| `PUT` | `/api/organizer/delegations/{id}` | `{scope, event_ids[]}` | `200 delegationDTO` |
| `DELETE` | `/api/organizer/delegations/{id}` | — | `200 {revoked: true}` |
| `POST` | `/api/organizer/delegations/{id}/approve` | — | `200 delegationDTO` |
| `POST` | `/api/organizer/delegations/{id}/decline` | — | `200 delegationDTO` |

### Admin Oversight Routes (`adminV1` → `/api/v1/admin/*`, `backend/main.go:237`; Guard: `Authenticate` + `RequirePlatformRole("Super Admin")` + CSRF)
| Method | Full Path | Response |
|---|---|---|
| `GET` | `/api/v1/admin/users/{id}/delegations` | `200 {owned: delegationDTO[], received: delegationDTO[]}` |
| `DELETE` | `/api/v1/admin/delegations/{id}` | `200 {revoked: true}` |

---

## 5. Data Model & Storage (`backend/migrations/0010_organizer_delegations.sql`)

- `organizer_delegations`: `id`, `owner_id` FK→`users CASCADE`, `delegate_id` FK→`users CASCADE`, `scope CHECK ('all','specific')`, `status CHECK ('pending','active','declined','revoked') DEFAULT 'pending'`, `requested_by`, `approved_by`, `note`, `created_at`, `decided_at`, `updated_at`, `CHECK (owner_id <> delegate_id)`, `UNIQUE (owner_id, delegate_id)`.
- `organizer_delegation_events`: `(delegation_id, event_id)` composite PK, both FK `ON DELETE CASCADE`.
- Indexes: `idx_org_delegations_delegate_status (delegate_id, status)`, `idx_org_delegations_owner_status (owner_id, status)`.

---

## 6. Configuration & Environment Variables

- **Env vars:** None.
- **Hardcoded constants**: Request JSON cap `1 MB` (`delegation/handler.go:244`); DB query timeout `3s`.

---

## 7. Cross-Feature Correlations

- **Auth Middleware (`01`)**: `RequireEventOwnership` and `RequireEventRole("Event Organizer")` implement the canonical `eventAccessQuery`.
- **Organizer Console & Venue Seating (`03`, `08`)**: **Broken seam** — `ListOrganizerEvents` and `GetOrganizerEvent` honor delegations, and `event_documents` omit the repo `organizer_id` filter, **but 21+ other per-event methods in `organizer/repository.go` and `organizer/seating.go` hard-filter `AND e.organizer_id = $1`!**
- **Event Detail (`02`)**: `GET /api/v1/events/{id}` checks `evt.OrganizerID == callerID` directly, blocking co-organizers from previewing unpublished delegated events.
- **Admin Console (`11`)**: `admin/repository.go:810-835` enforces SoD against active delegations; Admin UI embeds user delegations panel and revoke button.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **21+ Organizer & Seating repository methods break co-organizer access** (`backend/internal/organizer/repository.go`, `backend/internal/organizer/seating.go:96, 170`)
   - **What this is:** Per-event handlers already guarded by `middleware.RequireEventOwnership`.
   - **Problem:** Even though middleware approves active co-organizers (and `ListOrganizerEvents`/`GetOrganizerEvent` display delegated events), 21+ downstream repo methods (`UpdateOrganizerEvent`, `SetEventVenue`, `SetEventMapsURL`, `SetEventMaxTicketsPerOrder`, `SetEventCoverImage`, `DeleteOrganizerEvent`, `WithdrawEventFromReview`, `SetEventListed`, `SetEventArchived`, `PublishOrganizerEvent`, `List/Create/Update/DeleteTicketTier`, `ListEventOrders`, `ListEventAttendees`, `GetEventAnalytics`, `GetEventCheckInStats`, `CheckInAttendee`, `GetEventRevisions`, `RespondToEventRevision`, `GetEventSeating`, `SeedEventSeating`) still run `WHERE id = $1 AND organizer_id = $2`. Meanwhile `event_documents` works (no `organizer_id` filter).
   - **Fix:** Remove the redundant `AND organizer_id = $x` filter on routes already guarded by `RequireEventOwnership` (or share `eventAccessQuery` as a single helper), and explicitly decide which destructive operations (e.g., `DeleteOrganizerEvent`) should be owner-only.
   - **If we skip it:** Co-organizer delegation appears to succeed in UI, yet almost every workspace tab throws 404/500 or empty data for delegates.

2. **`EditScope` allows mutating `revoked`, `declined`, and `pending` delegations** (`backend/internal/delegation/service.go:136-151`)
   - **What this is:** `PUT /api/organizer/delegations/{id}`.
   - **Problem:** Never checks `d.Status == StatusActive`, allowing owners to alter scope/events on terminal (`revoked`/`declined`) rows or silently change a `pending` request before approving without notifying the delegate.
   - **Fix:** Reject `EditScope` unless `d.Status == StatusActive` (return `409 Conflict`).
   - **If we skip it:** Audit trails for historical revoked delegations can be rewritten after the fact.

### Should Fix
3. **`RequestAccess` validation gaps & ownership enumeration oracle** (`delegation/service.go:84-127`): Does not verify `IsVerifiedOrganizer` on `ownerID` or `delegateID` (asymmetry noted in `service_test.go:492`); submitting arbitrary `owner_id` + `event_ids` reveals which organizer owns any event ID (`422 EVENT_NOT_OWNED` vs `201`); allows unlimited re-request notification spam after decline/revoke.
4. **Duplicate `event_ids` fail with misleading error** (`delegation/repository.go:84-91, 249-256, 303-318`): Passing `[7, 7]` causes `COUNT(*)` (`1`) ≠ `len(eventIDs)` (`2`) → false `ErrEventNotOwned` (and would violate composite PK on insert). Deduplicate `eventIDs` in service normalization.
5. **SoD check misses platform-wide `Auditor` role** (`delegation/repository.go:324-354`): `DelegateAuditsCovered` checks only event-scoped `user_roles` (`ur.event_id IS NOT NULL`), allowing a platform-wide `Auditor` (`event_id IS NULL`) to be invited as a co-organizer for any event.
6. **`AdminRevoke` writes no audit log** (`delegation/service.go:220-239`): Discards `actorID` without writing to `activity_log` or `approved_by`.
7. **Frontend scope picker shows delegated events** (`CoOrganizersView.tsx:388`): Calls `listOrganizerEvents()` without filtering `!e.delegated`; selecting a delegated event triggers `422 EVENT_NOT_OWNED`.

### Nice to Have
8. Replace `IN (` + `strconv.Itoa` + `)` dynamic SQL builders (`delegation/repository.go:180-191, 308-314, 344-349`) with parameterized `= ANY($1::int[])`.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** `backend/internal/delegation/service_test.go` — one of only two test files in the repo; thoroughly covers service business logic via `fakeRepo`.
- **Missing tests:** SQL repository integration tests (`organizer_delegations` + `organizer_delegation_events`), HTTP handler tests, and end-to-end `middleware.RequireEventOwnership` + `organizer` repo tests (which would have immediately caught Finding #1).
