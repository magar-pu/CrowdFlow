# 07. Gate Scanner & Check-In System

**Status:** Broken — CRITICAL zero-auth exposure on all routes, hardcoded admin & TOTP backdoors, double-scan race condition  
**Backend:** `backend/internal/scanner/*` (plus duplicated check-in logic in `backend/internal/organizer/repository.go:26-131, 2924-3015`)  
**Frontend:** `frontend/src/app/scanner/[eventId]/page.tsx`, `frontend/src/app/(console)/organizer/events/[id]/*` (`WorkspaceScanner.tsx`, `AssignScannerModal.tsx`), `frontend/src/lib/api/scanner.ts`, `frontend/public/sw.js`

---

## 1. Product Overview

Provides "Zero-Login" mobile web gate check-in for event staff (using a QR-paired device token rather than full organizer accounts), gate & scanner device management inside the Organizer Event Workspace, and real-time check-in dashboards.

---

## 2. How It Works (End-to-End Flows)

```mermaid
sequenceDiagram
    participant EO as Organizer Console
    participant SC as /api/scanner/* [NO AUTH!]
    participant Staff as Gate Staff Mobile (/scanner/[eventId])
    participant PG as PostgreSQL

    EO->>SC: POST /events/{eventId}/gates + /devices {deviceName, gateId, staffName}
    SC->>PG: INSERT scanner_devices (device_token = "CF-SCAN-<24 hex>")
    SC-->>EO: 201 {device, deviceToken, scannerUrl} -> QRCodeSVG

    Staff->>Staff: Open /scanner/{eventId}?token=CF-SCAN-...
    Staff->>SC: POST /verify-device {token} (saves to localStorage)
    Staff->>Staff: Html5Qrcode camera (15 fps) scans attendee QR
    Staff->>SC: POST /checkin/{eventId} {qr_token, device_token}
    SC->>PG: Lookup ticket (TOTP v2 | v1 token | static UUID!) -> check status -> UPDATE used -> INSERT ticket_checkins
    SC-->>Staff: 200 {status: VALID|ALREADY_USED|INVALID|WRONG_EVENT|EXPIRED, attendeeName, seatNumber}
    Staff->>Staff: Audio beep + vibrate + 60s result overlay + 3s cooldown
```

### QR Verification Paths (`scanner/repository.go:154-295`)
1. `cleanQRToken` strips URL prefixes / `cf://ticket/` and base64-decodes if no `|` delimiter is present.
2. **TOTP v2 path** (contains `|`, `<ticketUUID>|<6-digit>`): validates HMAC-SHA1 TOTP with `300s` step and `±2` window tolerance (25-minute acceptance window), falling back to `deriveDefaultSecret(ticketID)` — **OR** accepts if `clientTOTP == "123456"` or `targetTicketID == "a04bb786-f3b2-45a3-af5e-49ea4cef4570"`.
3. **v1 / Static fallback** (no `|`): checks `ticket_tokens.secure_token` (600s window, `currentWindow - 1`), then falls back to `WHERE t.qr_signature = $1 OR t.id::text = $1`.
4. **Offline Mode Reality:** **NOT implemented.** The scanner UI only listens to `navigator.onLine` to display a status badge. `public/sw.js` only caches GET responses — check-in `POST`s fail immediately offline with no local queue or offline cryptographic validation.

---

## 3. Tech Stack & Libraries

- **Backend**: Go stdlib `net/http`, `database/sql` + `pgx/v5`, `crypto/hmac`, `crypto/sha1`, `crypto/rand`, `encoding/{base64,binary,hex}`.
- **Frontend**: `html5-qrcode` `2.3.8`, `qrcode.react` `4.2.0`, Web Audio API, `navigator.vibrate`, `localStorage`, Service Worker (`public/sw.js`, `public/manifest.json`).

---

## 4. API Surface & Contracts

All 11 routes are mounted **twice** on root `mux` (`backend/main.go:258`, `scanner/handler.go:23-61`) — under both `/api/scanner/*` AND `/api/v1/scanner/*`.  
**Auth / RBAC / CSRF Guards:** **NONE** on any route (CSRF bypassed at `middleware/csrf.go:25`).

| Method | Full Paths (both mounted) | Auth | Request / Response |
|---|---|---|---|
| `POST` | `/api/[v1/]scanner/checkin/{eventId}` | **NONE** | Req: `{qr_token, device_token}` → Res (always HTTP 200!): `CheckInResponse` |
| `GET` | `/api/[v1/]scanner/status/{eventId}` | **NONE** | `200 {eventId, eventName, status, totalGates, activeScanners}` |
| `GET` | `/api/[v1/]scanner/dashboard/{eventId}` | **NONE** | `200 {eventId, eventName, totalCheckedIn, totalCapacity, gateStats[], recentScans[]}` |
| `GET` | `/api/[v1/]scanner/event/{eventId}` | **NONE** | `200 {eventId, eventName}` |
| `POST` | `/api/[v1/]scanner/verify-device` | **NONE** | Req: `{token}` → `200`/`401 {valid, device?, message?}` |
| `POST` | `/api/[v1/]scanner/events/{eventId}/gates` | **NONE** | Req: `{name}` → `201 EventGate` |
| `GET` | `/api/[v1/]scanner/events/{eventId}/gates` | **NONE** | `200 EventGate[]` |
| `DELETE` | `/api/[v1/]scanner/events/{eventId}/gates/{gateId}` | **NONE** | `200 {message}` |
| `POST` | `/api/[v1/]scanner/events/{eventId}/devices` | **NONE** | Req: `{deviceName, gateId?, staffName, role}` → `201 {device, deviceToken, scannerUrl}` |
| `GET` | `/api/[v1/]scanner/events/{eventId}/devices` | **NONE** | `200 ScannerDevice[]` (**leaks plaintext `deviceToken`s!**) |
| `DELETE` | `/api/[v1/]scanner/events/{eventId}/devices/{deviceId}` | **NONE** | `200 {message}` |

*Note:* Organizer Console also has authenticated `POST /api/organizer/events/{id}/checkin` and `GET /api/organizer/events/{id}/checkin-stats` (`internal/organizer`), which copy-paste the same TOTP bugs.

---

## 5. Data Model & Storage (`backend/migrations/0008_scanner_system.sql`)

- `event_gates`: `id`, `event_id` FK→`events CASCADE`, `name VARCHAR(100)`, `status DEFAULT 'active'`, `created_at`.
- `scanner_devices`: `id`, `event_id` FK→`events`, `gate_id` FK→`event_gates SET NULL`, `device_name`, `device_token VARCHAR(255) UNIQUE`, `staff_name`, `role DEFAULT 'QR Scanner'`, `status DEFAULT 'online'`, `created_at`. (**No `expires_at` column** — tokens never expire!)
- `ticket_checkins`: `id`, `ticket_id UUID` FK→`tickets`, `event_id`, `gate_id`, `scanner_device_id`, `status VARCHAR(30)`, `checked_in_at`. (**No `UNIQUE(ticket_id)` constraint!**)
- `scanner_logs`: `id`, `scanner_device_id`, `event_id`, `action`, `detail`, `ip_address`, `response_time_ms`, `created_at`.

---

## 6. Configuration & Environment Variables

- **Env vars:** None.
- **Hardcoded constants & backdoors**:
  - Admin backdoor token: `"CF-SCAN-ADMIN123"` bound to `event_id = 18` (`scanner/service.go:52-62`, shown in UI placeholder at `scanner/[eventId]/page.tsx:427, 432`).
  - TOTP bypass: `"123456"` or UUID `"a04bb786-f3b2-45a3-af5e-49ea4cef4570"` (`scanner/repository.go:175`, `organizer/repository.go:2966`).
  - TOTP v2: HMAC-SHA1, `300s` interval, `±2` tolerance (25m). v1: `600s`, `-1` step.
  - Frontend fallback event ID `18` (`scanner/[eventId]/page.tsx:38`); overlay `60s`, cooldown `3s` (doc says `2s`).
  - `AssignScannerModal.tsx:16-17` permission and duration (4h–7d) selectors are **cosmetic only** — never sent to backend.

---

## 7. Cross-Feature Correlations

- **Digital Tickets (`06`)**: Verifies QR payloads generated by `DigitalTicketCard` / `ticketVault.ts`. Currently relies on the static-UUID fallback because `DigitalTicketCard` never puts TOTP into the QR.
- **Organizer Console (`08`)**: Manages gates/devices via `/api/scanner/events/{eventId}/*`; duplicates TOTP logic in `organizer/repository.go`; reads `ticket_checkins` and `scanner_logs` for check-in stats (avg latency always `0ms` because `scanner/repository.go` passes `responseTimeMs = 0`).
- **Admin Console (`11`)**: Admin's `/api/v1/admin/events/{id}/scanners` returns empty `[]` / `501 NOT_IMPLEMENTED`, completely disconnected from `scanner_devices`.

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Zero authentication or authorization on all 22 scanner routes** (`backend/internal/scanner/handler.go:23-61`, `middleware/csrf.go:25`)
   - **What this is:** Management routes (gates, devices, dashboard) and check-in route.
   - **Problem:** No `Authenticate`, `RequirePlatformRole`, or `RequireEventOwnership` on management endpoints, and `CheckIn` ignores invalid/missing `device_token`. Anyone on the internet can list plaintext `deviceToken`s for any event, delete all gates/devices, view live attendance dashboards, or check in arbitrary tickets.
   - **Fix:** Guard all gate/device/dashboard/status routes with `Authenticate` + `RequirePlatformRole("Event Organizer")` + `RequireEventOwnership` + CSRF; require a valid, active, non-expired `device_token` bound strictly to `device.EventID == eventID` on `POST /checkin/{eventId}` (via `X-Scanner-Token` header); store hashed device tokens in DB and return plaintext only once at creation.
   - **If we skip it:** Total takeover of every event's gate operations by any unauthenticated attacker.

2. **Hardcoded backdoors (`CF-SCAN-ADMIN123` and TOTP `123456`)** (`scanner/service.go:52-62`, `scanner/repository.go:175-178`, `organizer/repository.go:2966`)
   - **Problem:** `CF-SCAN-ADMIN123` auto-provisions a `"Head Gate Manager"` device on event 18; any ticket UUID paired with `|123456` passes TOTP validation.
   - **Fix:** Delete both backdoors immediately from `scanner` and `organizer`, and remove the placeholder hint from `scanner/[eventId]/page.tsx`.
   - **If we skip it:** Any scalper can bypass dynamic QR by appending `|123456` to any ticket UUID.

3. **Static-UUID fallback defeats dynamic QR** (`scanner/repository.go:199-203`, `organizer/repository.go:2973-2984`)
   - **Problem:** Any QR string without `|` matches `WHERE t.qr_signature = $1 OR t.id::text = $1`, accepting static ticket UUIDs forever.
   - **Fix:** Once `DigitalTicketCard` encodes `ticketId|totp` into `<QRCodeSVG>`, remove the static `t.id::text` fallback and tighten TOTP window to 30–60s (`±1`).
   - **If we skip it:** Static screenshots of tickets remain valid indefinitely.

4. **Check-in double-scan race condition & swallowed DB errors** (`scanner/repository.go:154-295`, `0008_scanner_system.sql:32-40`)
   - **Problem:** `SELECT` lacks `FOR UPDATE`, `UPDATE tickets` lacks `AND ticket_status <> 'used'` and **completely ignores `err` (`_, err = tx.Exec(...)`)**, `INSERT INTO ticket_checkins` only `fmt.Printf`s errors, and `ticket_checkins` lacks `UNIQUE(ticket_id)`. Two staff scanning the same screenshot simultaneously both get `VALID` (and failed DB updates still return `VALID`!).
   - **Fix:** Add `UNIQUE (ticket_id)` on `ticket_checkins` (for `status='VALID'`), lock the ticket row with `SELECT ... FOR UPDATE`, use `UPDATE tickets SET ticket_status='used' WHERE id=$1 AND ticket_status IN ('issued','ready')`, verify `RowsAffected() == 1`, and fail closed on any SQL error.
   - **If we skip it:** Multiple people walk through parallel gates on the same ticket.

5. **`deriveDefaultSecret` algorithm mismatch between frontend and backend** (`scanner/repository.go:118-130` vs `frontend/src/lib/ticketVault.ts:43-45`)
   - **Problem:** Frontend replaces non-Base32 chars (`0,1,8,9,-`) with `"A"`; backend strips them. Fallback TOTP codes never match for almost any UUID.
   - **Fix:** Remove deterministic UUID-derived fallback secrets entirely (always use CSPRNG Base32 `tickets.secret_key` generated at issuance) and extract shared verification logic into one Go package imported by both `scanner` and `organizer`.

### Should Fix
6. **Broken seat lookup SQL** (`scanner/repository.go:278`): Queries nonexistent columns `section_name, row_name, seat_number FROM event_seats_matrix` (instead of joining `seats`), silently falling back to `"General Seating"` on every seated ticket.
7. **Device token expiration & permissions are fake UI** (`AssignScannerModal.tsx:16-17`): Add `expires_at` and `permissions` columns to `scanner_devices` or remove the misleading controls.
8. **Zero telemetry in `scanner_logs`** (`scanner/repository.go:180, 213, 262, 299`): Always passes `ipAddress=""` and `responseTimeMs=0`, making `AvgScanMs` always `0`. Also runs `LogScan` outside the check-in transaction.
9. **Remove duplicated routes and duplicated TOTP logic**: Deduplicate `/api/scanner/*` vs `/api/v1/scanner/*` and eliminate copy-pasted check-in code in `internal/organizer/repository.go`.
10. **HTTP status semantics**: `handleCheckIn` returns 200 even on `SERVER_ERROR`; CRUD handlers return 500 on validation errors.

### Nice to Have
11. Implement true offline-first check-in (signed Ed25519 QR + IndexedDB scanned-ticket bloom/set + Background Sync queue) if venue cellular connectivity is unreliable.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/scanner/`).
- **Critical missing tests:** Concurrent check-in race test (only 1 of N parallel goroutines returns `VALID`), event-scoped device token enforcement, TOTP window boundary tests, wrong-event & already-used rejection, and gate/device RBAC authorization.
