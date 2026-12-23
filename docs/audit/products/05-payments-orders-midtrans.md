# 05. Payments, Orders & Midtrans Settlement

**Status:** Broken — CRITICAL security & money-integrity flaws (client-trusted pricing, unsigned webhooks, 1-ticket issuance bug, zero inventory coupling)  
**Backend:** `backend/internal/payment/*` (plus conflicting `POST /api/v1/orders/complete-payment` in `internal/ticket`)  
**Frontend:** `frontend/src/app/(user)/checkout/[event_id]/page.tsx`, `frontend/src/app/(user)/orders/page.tsx`, `frontend/src/app/orders/[order_id]/page.tsx`, `frontend/src/lib/api/payment.ts`, `frontend/src/lib/pricing.ts`

---

## 1. Product Overview

Creates buyer orders, generates Midtrans Snap payment tokens (`snap_token`), receives asynchronous Midtrans settlement webhooks, records order financial breakdowns, issues `tickets` rows upon payment, and emails E-Tickets via Resend.

---

## 2. How It Works (End-to-End Flows)

```mermaid
sequenceDiagram
    participant B as Buyer Browser
    participant Pay as Go Payment Handler
    participant PG as PostgreSQL
    participant MT as Midtrans Snap API
    participant Mail as Resend Mail

    B->>Pay: POST /api/v1/orders {event_id, payment_method, cart_items[]}
    Note right of Pay: BUG: trusts client unit_face_value & qty, sets all fees=0, ignores hold_token!
    Pay->>PG: INSERT INTO orders (status='pending', expires_at=+24h)
    Pay->>MT: snapClient.CreateTransaction(GrossAmt, EnabledPayments)
    MT-->>Pay: {token: snap_token}
    Pay-->>B: 200 {order_id, snap_token}

    B->>MT: window.snap.pay(snap_token)
    MT->>Pay: POST /api/v1/payment/webhook {order_id, transaction_status, ...}
    Note right of Pay: BUG: ZERO signature_key verification, no idempotency guard!
    Pay->>PG: UPDATE orders SET status='paid'
    Pay->>PG: INSERT 1 ticket (LIMIT 1 arbitrary tier, md5 secret, swallows error!)
    Pay-->>Mail: goroutine SendETicket (external api.qrserver.com QR of orderID)
    MT-->>B: onSuccess -> /orders/{order_id}
```

### Order Status Mapping (`payment/service.go:205-232`)
- `capture` + `fraud_status == "accept"` → `"paid"`
- `capture` + `fraud_status == "challenge"` → `"pending"`
- `settlement` → `"paid"`
- `cancel` | `deny` | `expire` → `"failed"`
- Any other status → `"pending"`

### Frontend Order Views
- `/orders` (`(user)/orders/page.tsx`): Actually a "My Tickets" carousel calling `GET /api/v1/my-tickets`, linking cards to `/orders/${ticket.order_id}`.
- `/orders/[order_id]` (`app/orders/[order_id]/page.tsx`): Also calls `GET /api/v1/my-tickets` and matches `orderId` or `ticketId` — silently falling back to `tickets[0]` or hardcoded mock data (`"test-ticket-id"`, `Rp 150,000`, `"Jakarta Convention Center"`) if not found! No buyer `GET /api/v1/orders` endpoint exists.

---

## 3. Tech Stack & Libraries

- **Backend**: Go `net/http`, `github.com/midtrans/midtrans-go` `v1.3.8` (`snap.Client`), `database/sql` + `pgx/v5`, `internal/mail` (`resend-go/v2`).
- **Frontend**: Midtrans `snap.js` (sandbox or production CDN), `frontend/src/lib/pricing.ts` (`calculatePriceBreakdown`, `formatIDR`), `generateTicketPdf`.

---

## 4. API Surface & Contracts

Mounted under `/api/v1` (`backend/main.go:205, 223`).

| Method | Full Path | Guards | Request DTO | Response DTO |
|---|---|---|---|---|
| `POST` | `/api/v1/orders` | `Authenticate` + CSRF | `{event_id, payment_method, cart_items: [{cart_item_id, ticket_category_id, ticket_category_name, sale_channel, unit_face_value, quantity, currency}]}` | `200 {order_id, snap_token}` |
| `POST` | `/api/v1/payment/webhook` | **Public**, CSRF bypassed (`csrf.go:25`) | Arbitrary JSON (`order_id, transaction_status, transaction_id, fraud_status`) | `200 {status: "ok"}` or `500 WEBHOOK_FAILED` |

*Note:* `middleware/csrf.go:25` bypasses ALL `/api/v1/payment/*` routes, not just `/webhook`.

---

## 5. Data Model & Storage

- **`orders`**: `id UUID PK`, `purchaser_id`, `event_id`, `order_type`, `ticket_face_value_total`, `platform_fee_rate`, `platform_fee`, `platform_fee_ppn`, `gateway_fee`, `gateway_fee_ppn`, `ppn_rate`, `entertainment_tax_rate`, `entertainment_tax_amount`, `gross_amount`, `net_amount`, `payment_provider`, `payment_type` (enum extended with `'snap'` in `backend/db/sql/01_alter_enum.sql`), `external_transaction_id`, `status`, `expires_at`.
- **`order_items`** (`0011_qr_ticket_tokens.sql`): `order_id`, `ticket_tier_id`, `quantity`, `unit_price`, `subtotal` — **created in DB but NEVER populated or queried by `payment`!**
- **`tickets`**: inserted directly in `payment/repository.go:47-67`.
- **Redis**: Not touched by `payment` at all.

---

## 6. Configuration & Environment Variables

- `MIDTRANS_SERVER_KEY` (empty logs warning; `"SB-"` prefix selects sandbox, else production).
- `MIDTRANS_ENV` (optional `"production"`|` "sandbox"` override — **missing from `backend/.env.example`**).
- `NEXT_PUBLIC_MIDTRANS_CLIENT_KEY` (`"SB-"` prefix selects `app.sandbox.midtrans.com/snap/snap.js`).
- **Fee/Tax Mismatch**:
  - **Backend (`payment/service.go:100-112`)**: `PlatformFee=0`, `PlatformFeePPN=0`, `GatewayFee=0`, `GatewayFeePPN=0`, `EntertainmentTax=0`, `PPNRate=11.0`, `GrossAmount = NetAmount = sum(client prices)`.
  - **Frontend (`frontend/src/lib/pricing.ts:28-51`)**: Primary platform fee `4%`, Resale `2%`, PPN `11%` on `(platform_fee + gateway_fee)`, gateway fees (`credit_card 2.9%`, `gopay/shopeepay 2%`, `qris 0.7%`, VA `Rp 4,000`).
- Hardcoded constants: `ExpiresAt = +24h` (vs booking `holdTTL = 10m`), mail timeout `5s`, fallback email `"buyer@crowdflow.com"`, fallback venue `"Gelora Bung Karno"`, fallback tier `"General Admission"`.

---

## 7. Cross-Feature Correlations

- **Booking (`04`)**: Disconnected — should consume `hold_token`, verify Redis locks, mark `event_seats_matrix.current_state = 'sold'`, increment `ticket_tiers.tickets_sold`, and delete temporary Redis locks upon settlement.
- **Digital Tickets (`06`)**: Reads the `tickets` rows created here; `internal/ticket` also exposes an unguarded `POST /api/v1/orders/complete-payment` that bypasses Midtrans completely.
- **Organizer / Auditor / Admin (`08`, `10`, `11`)**: Payout balances, finance summaries, and platform analytics all aggregate `orders.net_amount` and `orders.gross_amount` — meaning zeroed fees/taxes and missing `tickets_sold` increments corrupt downstream accounting across all three consoles!

---

## 8. Audit Findings & Limitations (Ponytail-Review)

### Must Fix
1. **Arbitrary client-controlled pricing & quantities** (`backend/internal/payment/service.go:88-96, 133-155`)
   - **What this is:** Order total calculation in `CreateMidtransTransaction`.
   - **Problem:** Sums `item.UnitFaceValue * float64(item.Quantity)` directly from the HTTP request JSON without reading `ticket_tiers.price` or verifying a `hold_token`. Accepts `Rp 1` or negative prices/quantities.
   - **Fix:** Require `hold_token`, resolve tier IDs and seats from the user's verified Redis hold, look up authoritative `ticket_tiers.price` and `events.entertainment_tax_rate` from PostgreSQL, compute all fees/taxes server-side (matching `.agents/02` settlement equation), and reject non-positive totals.
   - **If we skip it:** Any buyer can purchase VIP tickets for Rp 1 via DevTools/curl.

2. **Zero Midtrans webhook signature verification** (`backend/internal/payment/service.go:205-232`)
   - **What this is:** Public, CSRF-exempt `POST /api/v1/payment/webhook`.
   - **Problem:** Never validates Midtrans `signature_key` (`SHA512(order_id + status_code + gross_amount + MIDTRANS_SERVER_KEY)`), `status_code`, or `gross_amount`.
   - **Fix:** Compute expected SHA-512 hex digest, compare with `subtle.ConstantTimeCompare`, verify `gross_amount` matches `orders.gross_amount`, and reject mismatches with `403`.
   - **If we skip it:** Anyone on the internet can POST `{"order_id":"<uuid>","transaction_status":"settlement"}` and mark any order paid without paying a rupiah.

3. **Broken ticket issuance (always 1 ticket, wrong tier, weak secret, swallowed error)** (`backend/internal/payment/repository.go:45-68`)
   - **What this is:** Ticket generation inside `UpdateOrderStatus`.
   - **Problem:** Never populates `order_items`; always inserts **1** ticket regardless of quantity; picks `COALESCE((SELECT id FROM ticket_tiers WHERE event_id = o.event_id LIMIT 1), (SELECT id FROM ticket_tiers LIMIT 1), 1)` (can issue a ticket from a different event!); sets `unit_price = o.net_amount`; generates `secret_key = md5(random()::text)` instead of CSPRNG Base32; never sets `event_seats_matrix_id`; swallows the `ExecContext` error (`_, _ = ...`).
   - **Fix:** Persist `order_items` (and seat IDs) at order creation; on `paid` transition inside a single DB transaction, lock the order (`FOR UPDATE`), insert one ticket per `order_item` quantity/seat with `crypto/rand` Base32 `secret_key`, mark `event_seats_matrix.current_state = 'sold'`, increment `ticket_tiers.tickets_sold`, and propagate all SQL errors.
   - **If we skip it:** Multi-ticket orders only ever issue 1 ticket, on the wrong tier, with no seat assigned, and broken TOTP secrets.

4. **No webhook idempotency or state-machine guard** (`backend/internal/payment/repository.go:38-42`, `service.go:233-253`)
   - **What this is:** `UPDATE orders SET status = $1` on every webhook delivery.
   - **Problem:** A delayed `expire`/`cancel` webhook arriving after `settlement` overwrites `'paid'` back to `'failed'`. Duplicate `settlement` deliveries resend E-Ticket emails every time.
   - **Fix:** Only transition from `'pending'` (`UPDATE orders SET status=$1, updated_at=NOW() WHERE id=$2 AND status='pending' RETURNING id`) and only issue tickets/email when `RowsAffected() == 1`.
   - **If we skip it:** Paid orders get silently reverted to failed and buyers get spammed with duplicate emails.

5. **Frontend/backend fee & tax equation mismatch** (`frontend/src/lib/pricing.ts:28-145` vs `payment/service.go:100-112`)
   - **What this is:** Checkout UI breakdown vs backend `orders` amounts.
   - **Problem:** UI quotes 4% platform fee + gateway fee + 11% PPN (and `CheckoutSummary.tsx:161` hides the gateway fee line item), while backend charges `0` fees/taxes to Midtrans and stores `NetAmount == GrossAmount`.
   - **Fix:** Implement one authoritative pricing calculator on the backend (matching `.agents/02`), return the breakdown from a server quote/order endpoint, and render it verbatim in Checkout.
   - **If we skip it:** Buyers see one total on checkout and a completely different total in the Midtrans Snap popup, and CrowdFlow collects 0% platform revenue and 0% tax.

### Should Fix
6. **Orphaned pending orders & 24h vs 10m expiry mismatch** (`payment/service.go:116-174`): Order is inserted before `snapClient.CreateTransaction` succeeds and never rolled back on Midtrans failure; `ExpiresAt` is 24h while booking holds expire in 10m (Midtrans Snap `Expiry` should be capped to remaining hold TTL).
7. **`payment_method` contract mismatch & QRIS bug** (`payment/dto.go:5`, `service.go:184-203`, `pricing.ts:44-46`): Docs/TS say `"virtual_account"`, Go expects `"bca_va"|"bni_va"|"mandiri_bill"|...`, omits `bri_va`/`permata_va`, and maps `"qris"` to `snap.PaymentTypeGopay`.
8. **External QR API leak in E-Ticket email** (`payment/service.go:246`): Sends `orderID` to third-party `https://api.qrserver.com/v1/create-qr-code/` and renders a static QR instead of linking to the dynamic ticket page.
9. **Integer truncation mismatch** (`payment/service.go:142-155`): `int64(item.UnitFaceValue)` truncates floats without guaranteeing item sum equals `int64(order.GrossAmount)` (Midtrans rejects mismatched sums).
10. **Webhook returns HTTP 500 despite retry comment** (`payment/handler.go:69-74`).

### Nice to Have
11. Delete unused `GetOrderByID` (`payment/repository.go:74-86`), update `updated_at = NOW()` in `UpdateOrderStatus`, remove hardcoded fallback `"Gelora Bung Karno"` (`repository.go:94`), and remove silent fallback to `tickets[0]` / mock ticket in `orders/[order_id]/page.tsx:52-55`.

---

## 9. Test Coverage & Operational Readiness

- **Existing tests:** None (`0` test files in `backend/internal/payment/`).
- **Critical missing tests:** Midtrans SHA-512 webhook signature verification (valid, tampered, wrong amount), out-of-order/duplicate webhook idempotency, multi-tier + seated ticket issuance transaction, server-side fee/PPN/entertainment-tax precision math, and hold consumption on order creation.
