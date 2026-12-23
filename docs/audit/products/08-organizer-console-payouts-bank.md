# 08. Organizer Onboarding, Console, Payouts & Bank Accounts

**Status:** Live (CRITICAL publish-gate bypass, payout double-withdrawal race, document versioning bugs, and bank auto-verify flaw)  
**Backend:** `backend/internal/organizer/*`, `backend/internal/bankaccount/*`  
**Frontend:** `frontend/src/app/business/page.tsx`, `frontend/src/app/(console)/organizer/*` (except `co-organizers`), `frontend/src/app/(user)/profile/*`, `frontend/src/lib/api/{organizer,eorganizer,bankAccounts}.ts`

---

## 1. Product Overview

Covers the entire Event Organizer lifecycle: KYB business onboarding (`/business`), versioned legal document management (`KTP`, `NPWP`, `NIB`, `SIUP`), payout bank account registration & verification lockouts, the Organizer Console (`/organizer/*`) for drafting/submitting/publishing/archiving events, managing ticket tiers & event compliance documents, viewing orders/attendees/analytics, and requesting event revenue payouts.

---

## 2. How It Works (End-to-End Flows)

```mermaid
flowchart TD
    Apply["/business -> POST /api/organizer/apply (Turnstile + Private S3)"] --> KYB["Auditor Reviews KYB Docs (KTP/NPWP/NIB)"]
    KYB -->|"Approved -> Event Organizer role"| Draft["POST /api/organizer/events (Draft)"]
    Draft --> Setup["Set Venue, Cover (Public S3), Tiers, Seating, Event Docs (Private S3)"]
    Setup --> Publish["PATCH /api/organizer/events/{id}/publish (5 Submission Gates)"]
    Publish --> Review["Auditor Event Review & Revisions"]
    Review -->|"Approved"| GoLive["POST /api/organizer/events/{id}/listing (published_at = NOW)"]
    GoLive --> Sales["Ticket Sales (orders.status='paid')"]
    Sales --> Payout["POST /api/organizer/payout-request -> Auditor/Admin Settlement"]
```

### 2.1 The 5 Event Submission Gates (`PATCH /api/organizer/events/{id}/publish`)
1. **Account KYB Document Gate (`0027`)**: Organizer's `KTP`, `NPWP`, and `NIB` must be `verified` (unless `document_gate_exempt = true` for grandfathered organizers).
2. **Payout Bank Details Complete**: `organizer_applications` bank name, holder, and account number (8–20 digits) must be populated.
3. **Venue Assigned**: `events.venue_id IS NOT NULL`.
4. **Seating Complete**: If `layout_id IS NOT NULL`, `untiered_seats == 0`.
5. **Event Compliance Documents**: Required docs (`EVENT_PROPOSAL`, `CROWD_PERMIT`, `PIC_ID`; `VENUE_PERMIT` optional) must be uploaded and not `rejected`.

*Critical Bypass:* `POST /api/organizer/events` accepts `"status": "pending_review"` directly on creation, **skipping all 5 gates!** (See Finding #1.)

### 2.2 Document Storage & Versioning
- **Account KYB Docs**: Uploaded to **private** S3 bucket `organizers/documents/{userID}_{unixNano}_{docType}{ext}` after 512-byte magic-byte sniffing. Migration `0026` introduced `is_current` versioning (`POST /api/organizer/documents` sets old version `is_current=false` and inserts new `pending_verification` row). Viewed on-demand via 2-minute presigned URLs (`GET /api/organizer/documents/{docId}/url`).
- **Event Docs**: Uploaded to **private** S3 bucket `events/{eventID}/documents/{unixNano}_{docType}{ext}` (`ON CONFLICT (event_id, document_type) DO UPDATE` resets review status). Viewed via 2-minute presigned URL with `Cache-Control: no-store`.
- **Event Cover Images**: Uploaded to **public** S3 bucket `events/covers/{eventID}_{unixNano}{ext}` (`max-age=31536000`).

### 2.3 Bank Account & Payout Flow
- **Two Separate Bank Account Systems**:
  1. `organizer_applications.{bank_name, bank_account_holder, bank_account_number, bank_verification_status}` (`GET/PUT /api/organizer/payout-details`) — used by Organizer payouts & Auditor bank verification. Edits reset `bank_verification_status = 'unverified'` and are locked when active payouts exist.
  2. `user_bank_accounts` (`GET/POST /api/users/me/bank-accounts` in `internal/bankaccount`) — used on `/profile`, immediately sets `is_verified = true` with zero verification!
- **Payout Request**: `POST /api/organizer/payout-request` computes `available = SUM(paid orders.net_amount) - SUM(payouts.amount WHERE status IN ('pending','processed'))` and inserts a `pending` payout row.

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `database/sql` + `pgx/v5`, `internal/storage` (AWS SDK v2 S3 dual-bucket & dual-endpoint presigning), `time.LoadLocation("Asia/Jakarta")` (fallback fixed UTC+7 WIB), `backend/pkg/turnstile`.
- **Frontend**: Next.js `16.2.9`, React `19.2.4`, `OrganizerDataContext`, React Hook Form + Zod, `lucide-react`.

---

## 4. API Surface & Contracts

All routes are mounted on **root `mux`** (NOT `/api/v1`), at `/api/organizer/*`, `/api/notifications*`, and `/api/users/me/bank-accounts` (`backend/main.go:227, 254`).

| Group | Guard | Endpoints |
|---|---|---|
| **Onboarding & Account Docs** | `Authenticate` | `POST /api/organizer/apply`, `GET/PUT/DELETE /api/organizer/application`, `GET/POST /api/organizer/documents`, `GET /api/organizer/documents/{docId}/url`, `DELETE /api/organizer/documents/{docId}`, `GET /api/organizer/documents/readiness` |
| **Verified Organizer Console** | `Authenticate` + `Event Organizer` | `GET /api/organizer/dashboard`, `GET /api/notifications`, `PUT /api/notifications/read`, `GET/POST /api/organizer/events`, `GET /api/organizer/orders[/{id}]`, `GET /api/organizer/refunds`, `GET /api/organizer/attendees`, `GET/PUT /api/organizer/payout-details`, `GET /api/organizer/finance`, `GET /api/organizer/payouts`, `POST /api/organizer/payout-request`, `GET /api/organizer/analytics` |
| **Per-Event Workspace** | `Authenticate` + `Event Organizer` + `RequireEventOwnership` | `GET/PUT/DELETE /api/organizer/events/{id}`, `PUT .../venue`, `PUT .../maps-url`, `PUT .../max-tickets-per-order`, `POST .../cover`, `POST .../withdraw`, `PATCH .../publish`, `POST/DELETE .../listing`, `POST/DELETE .../archive`, `POST .../checkin`, `GET .../analytics`, `GET .../checkin-stats`, `GET .../orders`, `GET .../attendees`, `GET .../revisions`, `POST .../revisions/{revId}/respond`, `GET/POST .../documents`, `GET .../documents/{docId}/url`, `DELETE .../documents/{docId}`, `GET/POST/PUT/DELETE .../ticket-tiers[/{tierId}]`, `GET/PUT .../seating` |
| **User Bank Accounts** | `Authenticate` | `GET /api/users/me/bank-accounts`, `POST /api/users/me/bank-accounts` |

*Dead frontend wrappers:* `eorganizer.ts:703-719` calls `POST/PUT/DELETE /api/organizer/events/{id}/venue[/{sectionId}]` which do not exist on backend.

---

## 5. Data Model & Storage

- `organizer_applications` (`0003`, `0006`, `0022`, `0025`, `0027`): `user_id UNIQUE`, business fields, `status` (`pending|in_review|approved|rejected|needs_revision`), bank fields, `bank_verification_status` (`unverified|verified`), `bank_details_updated_at`, `bank_verified_by`, `bank_verified_at`, `document_gate_exempt`.
- `organizer_documents` (`0003`, `0026`, `0031`): `application_id`, `document_type`, `file_path`, `status`, `is_current`, `superseded_at`, `file_name`, `file_size`; partial unique index `(application_id, document_type) WHERE is_current`.
- `event_documents` (`0016`): `event_id`, `document_type`, `file_path`, `status`, `review_notes`, `UNIQUE(event_id, document_type)`.
- `payouts` (`0001`, `0023`, `0024`): `event_id`, `amount NUMERIC(12,2)`, `status payout_status` (`pending|processed|failed|approved|rejected|on_hold|need_revision`), `internal_notes`, `organizer_notes`.
- `payout_review_checks` (`0028`), `activity_log` (`0001`, `0028`), `notifications` (`0004`, `0013`), `user_bank_accounts`.

---

## 6. Configuration & Environment Variables

- Storage: `S3_ENDPOINT`, `S3_PUBLIC_ENDPOINT`, `S3_ACCESS_KEY_ID`, `S3_SECRET_ACCESS_KEY`, `S3_PUBLIC_BUCKET_NAME`, `S3_PRIVATE_BUCKET_NAME`, `S3_REGION`, `S3_PUBLIC_BASE_URL`.
- Turnstile: `TURNSTILE_SECRET_KEY`, `TURNSTILE_REQUIRED`.
- Hardcoded constants: `maxDocumentBytes = 10 MB`, `maxUploadRequestBytes = 12 MB`, `maxCoverImageBytes = 10 MB`, `eventDocumentURLTTL = 2m`, `GetAccountDocumentURL = 2m`, `GetApplication` presign = `15m`, `maxTicketsPerOrderCeiling = 100`, `mapsURLHosts` allowlist (`google.com/maps`, `maps.google.com`, `goo.gl/maps`, `maps.app.goo.gl`), bank account length `8–20` digits, default `entertainment_tax_rate = 10.0` (buyer-borne).

---

## 7. Cross-Feature Correlations

- **Auditor Portal (`10`)**: Reviews KYB apps/docs, event docs, revisions, bank accounts, and payouts.
- **Co-Organizer Delegation (`09`)**: **Broken integration** — 21+ per-event repo methods still filter `AND e.organizer_id = $1`, blocking authorized co-organizers after middleware approves them!
- **Booking & Discovery (`02`, `04`)**: Reads `published_at`, `archived_at`, `max_tickets_per_order`, `ticket_tiers.sales_start/sales_end`, `event_seats_matrix`.
- **Gate Scanner (`07`)**: Shares `ticket_checkins`/`scanner_logs` and duplicates buggy TOTP verification code.
- **Super Admin (`11`)**: Shares `payouts` and direct `Event Organizer` role grants (handled via lazy `organizer_applications` creation + migration `0027`).

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Complete 5-gate publish bypass via `CreateOrganizerEvent`** (`backend/internal/organizer/repository.go:1965-1968`)
   - **What this is:** Draft event creation endpoint `POST /api/organizer/events`.
   - **Problem:** Accepts `"status": "pending_review"` or `"scheduled"` in the request payload and writes `'pending_review'` directly to PostgreSQL — bypassing all 5 gates (verified KYB docs, payout bank details, venue, seating tiers, and event compliance docs).
   - **Fix:** Always force `dbStatus = "draft"` on creation; only `PublishOrganizerEvent` may transition to `'pending_review'`.
   - **If we skip it:** Unverified organizers with zero documents or bank details can flood the Auditor approval queue.

2. **Payout double-withdrawal race & missing lifecycle statuses** (`backend/internal/organizer/repository.go:1750-1787`)
   - **What this is:** `POST /api/organizer/payout-request` available-balance check and insert.
   - **Problem:** (a) No transaction and no `FOR UPDATE` / advisory lock — concurrent requests read the same available balance and double-withdraw. (b) Subtracts only `status IN ('pending','processed')`, ignoring `'approved'`, `'on_hold'`, and `'need_revision'` added in migration `0023` — once an Auditor approves a payout, the organizer can immediately withdraw the **full amount a second time**. (c) Never subtracts approved `refunds.final_disbursed_amount`.
   - **Fix:** Acquire a per-event transaction lock (`SELECT id FROM events WHERE id=$1 FOR UPDATE`), subtract all non-terminal/committed statuses (`pending`, `approved`, `on_hold`, `need_revision`, `processed`) plus approved refunds, and insert the payout inside the same transaction.
   - **If we skip it:** Organizers can drain multiples of their event revenue via race conditions or post-approval re-requests.

3. **`payoutDetailsLockReason` misses active payout statuses & races** (`organizer/repository.go:2345-2355, 2434-2450`)
   - **Problem:** Only locks bank edits on `status IN ('pending','processed')` (ignoring `approved`/`on_hold`/`need_revision`) and lacks `FOR UPDATE` on `organizer_applications`, allowing bank redirection during in-flight payouts.
   - **Fix:** Lock `organizer_applications` with `FOR UPDATE` and include all active payout statuses in the lock check.

4. **`UpdateApplication` breaks `is_current` document versioning & embeds 15m bearer URLs** (`organizer/repository.go:580-585, 605-624`, `service.go:479-486`)
   - **Problem:** Re-uploading docs in `PUT /api/organizer/application` inserts rows without setting old ones `is_current = FALSE` (violating unique index `organizer_documents_one_current_per_type` from `0026`) and omits `file_name`/`file_size`. `getDocuments()` also omits `AND is_current`, returning superseded rejected docs with 15-minute presigned URLs embedded in the JSON.
   - **Fix:** Reuse the versioned upsert pattern from `ReplaceAccountDocument` and filter `AND is_current = TRUE`; switch to on-demand 2m `/url` calls.

5. **Broken auditor notifications on revision response** (`organizer/repository.go:3272`)
   - **Problem:** Runs `SELECT id FROM users WHERE role = 'auditor' OR role = 'admin'`, but `users` has **no `role` column** (roles live in `user_roles`/`roles`). Error is silently ignored (`if err == nil`), so auditors are never notified when organizers respond to revisions.
   - **Fix:** Join `user_roles ur JOIN roles r ON ur.role_id = r.id WHERE r.role_name IN ('Auditor', 'Super Admin')`.

### Should Fix
6. **`GetFinanceSummary` overstates withdrawable balance** (`organizer/repository.go:1707-1715`): Subtracts only `'processed'` payouts and ignores `pending`/`approved`/`on_hold` and `RefundedAmount`.
7. **`bankaccount` auto-verifies all accounts with zero validation** (`internal/bankaccount/service.go:22-30`, `handler.go:66-70`): Sets `IsVerified: true` immediately, lacks digit/length/duplicate checks and update/delete endpoints.
8. **Orphaned PII files in private S3 & unsanitized extension** (`organizer/service.go:103-118, 189-203, 298-319`): Failed DB writes leave KTP/NPWP scans stranded in S3; `filepath.Ext(doc.Filename)` is appended verbatim without allowlist.
9. **`UpdateOrganizerEvent` & `SetEventVenue` mutate `approved`/live events** (`organizer/repository.go:2059, 2148`): Only block `pending_review`, allowing post-approval/post-sale title, date, or venue edits on GA events.
10. **Frontend `FinanceView.tsx` hardcoded fake bank & broken event selector** (`FinanceView.tsx:47, 147, 151`): Displays hardcoded `"Chase Bank (•••• 9876)"` for every payout, always requests payouts against `activeEvents[0]`, and renders `approved`/`rejected`/`on_hold`/`need_revision` with `status-pending` styling.
11. **Query data bugs**: `GetOrderDetails` (`repository.go:1475`) hardcodes `"General Admission"`; `ListAttendees`/`ListEventAttendees` (`:1592, 1630`) report `t.created_at` as `CheckInTime` instead of `ticket_checkins.checked_in_at`; `CheckInAttendee` (`:2966`) duplicates scanner's `123456` backdoor and double-scan race.

### Nice to Have
12. Remove dead frontend venue-section helpers (`eorganizer.ts:703-719`) and consolidate the two separate bank account tables (`organizer_applications` vs `user_bank_accounts`) so there is one source of truth.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `internal/organizer` or `internal/bankaccount`).
- **Critical missing tests:** Concurrent `RequestPayout` double-withdrawal race, all 5 `PublishOrganizerEvent` gates, `CreateOrganizerEvent` forced-draft status, `UpdateApplication` document versioning, and revision-response notification delivery.
