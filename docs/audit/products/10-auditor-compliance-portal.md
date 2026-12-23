# 10. Compliance & Auditor Portal

**Status:** Live (HIGH security/money-safety gaps: `ApproveOrganizer` wipes platform roles, payout transitions lack locks/guards, `is_current` doc versioning omitted)  
**Backend:** `backend/internal/auditor/*`  
**Frontend:** `frontend/src/app/(console)/auditor/*`, `frontend/src/lib/api/auditor.ts`

---

## 1. Product Overview

Independent compliance portal for platform `Auditor` (and `Super Admin`) reviewers to audit:
1. **Organizer KYB Applications** (`organizer_applications` + `organizer_documents`: `KTP`, `NPWP`, `NIB`, `SIUP`).
2. **Event Compliance Reviews** (`auditor_event_reviews`, `event_documents`, structured multi-item revision loops via `auditor_revisions`, and final `approve`/`reject`/`request-changes` decisions).
3. **Payout Verification** (bank account digit confirmation, automated duplicate/revenue fraud signal display, 11-item review checklist, and `approve`/`reject`/`hold`/`revision` workflow).

---

## 2. How It Works (End-to-End Flows)

```mermaid
flowchart LR
    Org["Organizer Console (Domain 08)"] -->|"KYB / Event Submit / Payout Req"| PG[(PostgreSQL + Private S3)]
    AudUI["/auditor/* (AuditorDataContext)"] -->|"GET/POST/PATCH /api/v1/auditor/*"| AudAPI["Go Auditor Handler"]
    AudAPI -->|"2m Presigned URLs"| S3["Private S3/R2 Bucket"]
    AudAPI --> PG
    AudAPI -->|"async goroutine"| Notif["notifications (Auditors / Organizers)"]
    PG -->|"Approved Payouts"| Admin["Super Admin Finance (Domain 11)"]
```

### Key Workflows
- **Dashboard & Data Loading (`AuditorDataContext.tsx`)**: On mount, fetches dashboard stats, reviews, documents, organizers, payouts, and notifications (`limit=100`).
- **Event Review & Revision Loop**: Auditors inspect event details, private S3 compliance docs (2-minute presigned URLs), and organizer KYB status; they can file structured `auditor_revisions` (9-state vocabulary enforced by `0020`), verify/reject individual docs, and approve/reject/request changes.
- **Payout Verification**: `GET /api/v1/auditor/payouts/{id}` aggregates paid/refunded `orders`, checks `organizer_applications.bank_verification_status`, surfaces fraud signals, and returns `payout_review_checks` (11 fixed keys from `0028`). Auditors confirm the organizer's bank account number via `POST .../verify-bank` before approving, holding, revising, or rejecting.

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `database/sql` + `pgx/v5`, `internal/storage` (S3 presigned URLs), `internal/middleware`, `internal/response`.
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, `AuditorDataContext` / `AuditorReviewContext`, `lucide-react`.

---

## 4. API Surface & Contracts

Mounted directly on root `mux` with hardcoded `/api/v1/auditor/*` paths (`backend/main.go:250`, `auditor/handler.go:29-95`). All routes guarded by `Authenticate` + `RequirePlatformRole("Auditor", "Super Admin")` + CSRF on mutations.

| Area | Endpoints |
|---|---|
| **Dashboard & Activity** | `GET /api/v1/auditor/dashboard`, `GET /api/v1/auditor/activity` |
| **Event Reviews** | `GET /api/v1/auditor/reviews`, `GET /api/v1/auditor/reviews/{id}`, `POST .../approve`, `POST .../reject`, `POST .../request-changes`, `PATCH .../stage` *(uncalled)* |
| **Revisions** | `GET/POST /api/v1/auditor/reviews/{id}/revisions`, `PUT /api/v1/auditor/revisions/{revId}/status` |
| **Review Docs** | `PATCH /api/v1/auditor/reviews/{id}/documents/{docId}/{verify,reject}`, `PATCH .../event-documents/{docId}/{verify,reject}`, `GET .../documents/{docId}/url?source=organizer\|event` (`Cache-Control: no-store`) |
| **Account Docs** | `GET /api/v1/auditor/documents`, `GET .../documents/{id}`, `PATCH .../{verify,reject}`, `GET .../documents/{id}/url` *(missing `no-store`)* |
| **Organizers (KYB)** | `GET /api/v1/auditor/organizers`, `GET .../organizers/{id}`, `POST .../approve`, `POST .../reject`, `PATCH .../status` |
| **Payouts** | `GET /api/v1/auditor/payouts`, `GET .../payouts/{id}`, `POST .../{approve,reject,hold,revision,verify-bank}`, `PATCH .../notes`, `PATCH .../checks` *(uncalled by frontend)* |
| **Notifications** | `GET /api/v1/auditor/notifications`, `PUT /api/v1/auditor/notifications/read` |

---

## 5. Data Model & Storage

- `auditor_event_reviews` (`0005`, `0007`): `event_id UNIQUE`, `reviewer_id`, `stage CHECK ('Submitted'|'Document Verification'|'Event Validation'|'Final Approval')`, `notes`, `assigned_auditor_name`.
- `auditor_revisions` (`0005`, `0012`, `0019`, `0020`): `event_id`, `auditor_id`, `category`, `title`, `description`, `required_action`, `priority`, `status` (9-value `CHECK`: `Draft|Sent|Viewed|In Progress|Resubmitted|Verified|Resolved|Rejected|Expired`), `deadline`, `organizer_comment`, `organizer_action_taken`, `organizer_documents_changed JSONB`, `responded_at`; partial index `idx_auditor_revisions_awaiting`.
- `auditor_document_reviews` (`0005`): `document_id` FK→`organizer_documents` (does NOT cover `event_documents`).
- `organizer_review_log` (`0005`): **dead table** (never read or written in Go).
- `payout_review_checks` (`0028`): `UNIQUE(payout_id, item_key)` with 11-key `CHECK`.
- Shared modified tables: `events`, `organizer_applications`, `organizer_documents` (`0026` `is_current`), `event_documents` (`0016`), `payouts` (`0023`/`0024`), `activity_log`, `notifications`.

---

## 6. Configuration & Environment Variables

- `S3_PUBLIC_BASE_URL` (`auditor/repository.go:2879`, default `"http://localhost:9000/crowdflow-public"`).
- Hardcoded constants: `documentURLTTL = 2m` (`auditor/service.go:15`); `requiredEventDocTypes = ["EVENT_PROPOSAL","CROWD_PERMIT","PIC_ID"]` (duplicated from `organizer`); `payoutReviewItemDefs` (11 keys); `terminalPayoutStatuses` (`approved|rejected|processed|failed`); hardcoded `0.05`/`0.02` fee rates in `GetEventReview` (`repository.go:678-679`); DB timeouts `3s`/`5s`.

---

## 7. Cross-Feature Correlations

- **Organizer Console (`08`)**: Upstream producer of KYB apps, event submissions, revision responses, and payout requests.
- **Super Admin Console (`11`)**: Downstream executor of approved payouts — **severely misaligned** (Admin collapses `approved`/`on_hold`/`need_revision`/`rejected` to `"Pending"` and cannot process Auditor-`approved` payouts!).
- **Payments & Booking (`04`, `05`)**: `GetEventReview` reads `ticket_tiers.tickets_sold` (always `0` because `payment` never increments it), whereas `GetPayout` aggregates `orders`.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **`ApproveOrganizer` deletes ALL existing platform roles for the user** (`backend/internal/auditor/repository.go:1750-1763`)
   - **What this is:** Role grant step when approving an organizer application.
   - **Problem:** Runs `DELETE FROM user_roles WHERE user_id = $1 AND event_id IS NULL` before inserting `Event Organizer`. If a `Super Admin` or `Auditor` submits and gets an organizer application approved, their `Super Admin`/`Auditor` role is permanently wiped.
   - **Fix:** Replace the `DELETE` with `INSERT INTO user_roles (user_id, role_id) VALUES ($1, $2) ON CONFLICT (user_id, role_id) WHERE event_id IS NULL DO NOTHING` (only remove the base `User` role if desired).
   - **If we skip it:** Approving an internal staff member's organizer application locks them out of Admin/Auditor consoles.

2. **Payout decisions lack `FOR UPDATE` locks, terminal-status guards, and verification gates** (`backend/internal/auditor/repository.go:2505-2745`)
   - **What this is:** `ApprovePayout`, `RejectPayout`, `HoldPayout`, `RevisePayout`, `UpdatePayoutNotes`.
   - **Problem:** None lock the `payouts` row or reject transitions out of terminal states (`processed`, `rejected`, `failed`). An auditor can re-approve a `rejected` or `processed` payout, reject an already-disbursed payout, or approve without requiring `bank_verification_status == 'verified'`, zero duplicates, or `amount <= netRevenue`.
   - **Fix:** Lock `payouts` with `SELECT status, event_id, amount FROM payouts WHERE id=$1 FOR UPDATE`, enforce an explicit state machine (matching `terminalPayoutStatuses`), and require `bank_verification_status == 'verified'` + non-exceeding balance inside `ApprovePayout`.
   - **If we skip it:** Payout accounting becomes corrupted and unverified bank accounts can be approved for disbursement.

3. **`organizer_documents.is_current = TRUE` is never filtered anywhere in `auditor`** (`backend/internal/auditor/repository.go:58, 166, 259, 507, 876, 1555, 1665`)
   - **What this is:** Document queries across dashboard, reviews, organizer detail, and license status checks.
   - **Problem:** Migration `0026` introduced document versioning (`is_current`), but every auditor query reads superseded historical rows. An old verified `NIB` masks a newly uploaded pending/rejected version, and superseded rejected docs inflate pending counts and drag down compliance scores.
   - **Fix:** Add `AND is_current = TRUE` to all `organizer_documents` queries in `auditor/repository.go`.
   - **If we skip it:** Organizers who re-upload KYB docs are judged on stale/superseded versions.

4. **TOCTOU race in `VerifyPayoutBankAccount`** (`backend/internal/auditor/repository.go:2659-2691`)
   - **Problem:** Reads `oa.bank_account_number` without `FOR UPDATE`, compares it, then sets `bank_verification_status = 'verified'`. A concurrent `PUT /api/organizer/payout-details` can swap the bank account between the check and the update.
   - **Fix:** Wrap in a transaction with `SELECT bank_account_number FROM organizer_applications WHERE user_id=$1 FOR UPDATE`.

### Should Fix
5. **Payout review checklist (`0028`) is not wired to the frontend** (`frontend/src/lib/api/auditor.ts`, `AuditorDataContext.tsx:241, 274-284`): Backend exposes `PATCH /api/v1/auditor/payouts/{id}/checks`, but `auditor.ts` has no client function and checklist toggles live only in React state (wiped on page reload).
6. **Sales & bank data inconsistency between `GetEventReview` and `GetPayout`** (`auditor/repository.go:636, 678-705, 2058-2062`): `GetEventReview` reads `ticket_tiers.tickets_sold` (always 0), uses hardcoded `5%/2%` fees, and prefers `user_bank_accounts`; `GetPayout` sums `orders` and reads only `organizer_applications`.
7. **`ListDocuments` contradicts dashboard count and breaks pagination** (`auditor/repository.go:58, 1388, 1443-1445`, `AuditorDataContext.tsx:146`): Excludes `KTP/NPWP/NIB/SIUP` and `event_documents` while dashboard counts all `organizer_documents`; category filtering happens in Go *after* SQL `LIMIT/OFFSET`, producing short/empty pages; sidebar badge uses unread notifications count instead of pending docs.
8. **`AddEventRevision` / `UpdateRevisionStatus` bypasses document checks and isn't transactional** (`auditor/repository.go:1168-1245`): Swallows SQL errors, skips audit logs, auto-sets `events.status = 'approved'` when all revisions are `'Resolved'` even if required documents are missing/rejected, and returns HTTP 500 for not-found revisions.
9. **IDOR / missing ownership scoping on event-document routes** (`auditor/handler.go:349-388, 807-862`, `repository.go:1254-1325`): `{docId}` is never verified to belong to path `{id}` (event ID); `Verify/RejectReviewDocument` skip `RowsAffected()`; `handleGetAccountDocumentViewURL` omits `Cache-Control: no-store`.
10. **Organizers are never notified of KYB or payout decisions**: `Approve/Reject/UpdateOrganizer` send zero notifications; payout actions notify only auditors (`CreateNotificationForAuditors`).

### Nice to Have
11. Fix minor drift: hardcoded `Deadline = "3 Days"` (`repository.go:804`), hardcoded `FraudAlerts = 0` (`:79`), ignored `page` param in `ListActivity` (`service.go:55-63`), uncapped `limit`, no-op `ReplaceAll("localhost:9000","localhost:9000")` (`:2876`), unused `PATCH .../stage` route, and dead `organizer_review_log` table.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/auditor/`).
- **Critical missing tests:** `ApproveOrganizer` role preservation, payout state-transition & bank-verification guards, `is_current = TRUE` doc filtering, `VerifyPayoutBankAccount` concurrency race, and revision resolution without auto-approving invalid events.
