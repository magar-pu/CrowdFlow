package payment

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"strconv"
	"strings"

	"github.com/redis/go-redis/v9"
)

type PostgresRepository struct {
	db    *sql.DB
	redis *redis.Client
}

func NewPostgresRepository(db *sql.DB, redisClient *redis.Client) *PostgresRepository {
	return &PostgresRepository{db: db, redis: redisClient}
}

// holdMetadata mirrors booking.HoldRequest JSON stored in Redis under hold:{token}.
type holdMetadata struct {
	UserID       int   `json:"user_id,omitempty"`
	EventID      int   `json:"event_id"`
	SeatIDs      []int `json:"seat_ids,omitempty"`
	TicketTierID int   `json:"ticket_tier_id,omitempty"`
	Quantity     int   `json:"quantity,omitempty"`
}

var releaseSeatIfMatchScript = redis.NewScript(`
if redis.call("GET", KEYS[1]) == ARGV[1] then
	return redis.call("DEL", KEYS[1])
else
	return 0
end
`)

func holdKey(token string) string {
	return "hold:" + token
}

func seatLockKey(eventID, seatID int) string {
	return fmt.Sprintf("lock:event:%d:seat:%d", eventID, seatID)
}

func gaCapacityKey(ticketTierID int) string {
	return fmt.Sprintf("event:ticket_tier:%d:capacity", ticketTierID)
}

func intArrayLiteral(ids []int) string {
	if len(ids) == 0 {
		return "{}"
	}
	var b strings.Builder
	b.WriteByte('{')
	for i, id := range ids {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Itoa(id))
	}
	b.WriteByte('}')
	return b.String()
}

func generateBase32Secret() (string, error) {
	const charset = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	b := make([]byte, 32)
	max := big.NewInt(int64(len(charset)))
	for i := range b {
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", fmt.Errorf("failed to generate ticket secret: %w", err)
		}
		b[i] = charset[n.Int64()]
	}
	return string(b), nil
}

// ResolveHoldForCheckout reads the buyer's active Redis hold and resolves
// authoritative prices, tax settings, and event_seats_matrix IDs from Postgres.
func (r *PostgresRepository) ResolveHoldForCheckout(ctx context.Context, holdToken string, userID int) (*HoldSnapshot, error) {
	if r.redis == nil {
		return nil, errors.New("redis client not configured")
	}

	raw, err := r.redis.Get(ctx, holdKey(holdToken)).Bytes()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return nil, ErrHoldExpired
		}
		return nil, err
	}

	ttl, err := r.redis.TTL(ctx, holdKey(holdToken)).Result()
	if err != nil {
		return nil, err
	}
	if ttl <= 0 {
		return nil, ErrHoldExpired
	}

	var meta holdMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return nil, fmt.Errorf("corrupted hold metadata: %w", err)
	}
	if meta.UserID != 0 && meta.UserID != userID {
		return nil, ErrHoldForbidden
	}

	snap := &HoldSnapshot{
		HoldToken: holdToken,
		UserID:    userID,
		EventID:   meta.EventID,
		TTL:       ttl,
		Items:     []OrderItemInput{},
	}

	// General Admission hold
	if len(meta.SeatIDs) == 0 {
		if meta.TicketTierID <= 0 || meta.Quantity <= 0 {
			return nil, ErrInvalidRequest
		}
		var item OrderItemInput
		item.TicketTierID = meta.TicketTierID
		item.Quantity = meta.Quantity

		var bookable bool
		err := r.db.QueryRowContext(ctx, `
			SELECT tt.name, tt.price, tt.event_id, e.event_name,
			       COALESCE(e.entertainment_tax_rate, 0),
			       COALESCE(e.entertainment_tax_passed_to_buyer, false),
			       (e.status = 'approved' AND e.published_at IS NOT NULL AND e.archived_at IS NULL
			        AND tt.visibility = 'public' AND tt.sales_start <= now() AND tt.sales_end >= now())
			FROM ticket_tiers tt
			JOIN events e ON e.id = tt.event_id
			WHERE tt.id = $1
		`, meta.TicketTierID).Scan(
			&item.TierName, &item.UnitPrice, &snap.EventID, &snap.EventTitle,
			&snap.EntertainmentTaxRate, &snap.EntertainmentTaxPassedBuyer, &bookable,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrHoldExpired
		}
		if err != nil {
			return nil, err
		}
		if !bookable {
			return nil, fmt.Errorf("%w: ticket sales are closed", ErrHoldExpired)
		}
		snap.Items = append(snap.Items, item)
		return snap, nil
	}

	// Assigned seating hold: resolve every seat to its event_seats_matrix.id and tier
	rows, err := r.db.QueryContext(ctx, `
		SELECT esm.id, esm.current_state::text, tt.id, tt.name, tt.price,
		       e.id, e.event_name,
		       COALESCE(e.entertainment_tax_rate, 0),
		       COALESCE(e.entertainment_tax_passed_to_buyer, false),
		       (e.status = 'approved' AND e.published_at IS NOT NULL AND e.archived_at IS NULL
		        AND tt.visibility = 'public' AND tt.sales_start <= now() AND tt.sales_end >= now())
		FROM event_seats_matrix esm
		JOIN ticket_tiers tt ON tt.id = esm.ticket_tier_id
		JOIN events e ON e.id = esm.event_id
		WHERE esm.event_id = $1 AND esm.seat_id = ANY($2::int[])
		ORDER BY tt.price, tt.id, esm.id
	`, meta.EventID, intArrayLiteral(meta.SeatIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	byTier := map[int]int{}
	resolvedSeats := 0
	for rows.Next() {
		var esmID, tierID, eventID int
		var seatState, tierName, eventName string
		var price, entTaxRate float64
		var entTaxPassed, bookable bool
		if err := rows.Scan(
			&esmID, &seatState, &tierID, &tierName, &price,
			&eventID, &eventName, &entTaxRate, &entTaxPassed, &bookable,
		); err != nil {
			return nil, err
		}
		if seatState != "available" {
			return nil, ErrSeatsNoLongerAvail
		}
		if !bookable {
			return nil, fmt.Errorf("%w: ticket sales are closed", ErrHoldExpired)
		}

		snap.EventID = eventID
		snap.EventTitle = eventName
		snap.EntertainmentTaxRate = entTaxRate
		snap.EntertainmentTaxPassedBuyer = entTaxPassed

		idx, exists := byTier[tierID]
		if !exists {
			snap.Items = append(snap.Items, OrderItemInput{
				TicketTierID:  tierID,
				TierName:      tierName,
				UnitPrice:     price,
				Quantity:      0,
				SeatMatrixIDs: []int{},
			})
			idx = len(snap.Items) - 1
			byTier[tierID] = idx
		}
		snap.Items[idx].Quantity++
		snap.Items[idx].SeatMatrixIDs = append(snap.Items[idx].SeatMatrixIDs, esmID)
		resolvedSeats++
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if resolvedSeats != len(meta.SeatIDs) {
		return nil, ErrSeatsNoLongerAvail
	}

	return snap, nil
}

func (r *PostgresRepository) FindExistingOrderByHoldToken(ctx context.Context, holdToken string, userID int) (*Order, error) {
	if holdToken == "" {
		return nil, nil
	}
	order := &Order{}
	var snapToken, snapRedirect, extTxID sql.NullString
	var paidAt sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT id, purchaser_id, event_id, order_type::text, quantity,
		       gross_amount, net_amount, status::text, payment_provider, payment_type::text,
		       snap_token, snap_redirect_url, external_transaction_id, expires_at, paid_at
		FROM orders
		WHERE hold_token = $1
	`, holdToken).Scan(
		&order.ID, &order.PurchaserID, &order.EventID, &order.OrderType, &order.Quantity,
		&order.GrossAmount, &order.NetAmount, &order.Status, &order.PaymentProvider, &order.PaymentType,
		&snapToken, &snapRedirect, &extTxID, &order.ExpiresAt, &paidAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if order.PurchaserID != userID {
		return nil, ErrHoldForbidden
	}
	order.HoldToken = holdToken
	if snapToken.Valid {
		order.SnapToken = snapToken.String
	}
	if snapRedirect.Valid {
		order.SnapRedirectURL = snapRedirect.String
	}
	if extTxID.Valid {
		order.ExternalTransactionID = extTxID.String
	}
	if paidAt.Valid {
		order.PaidAt = &paidAt.Time
	}
	return order, nil
}

func (r *PostgresRepository) CreateOrderWithItems(ctx context.Context, order *Order, items []OrderItemInput) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var holdTok sql.NullString
	if order.HoldToken != "" {
		holdTok = sql.NullString{String: order.HoldToken, Valid: true}
	}

	err = tx.QueryRowContext(ctx, `
		INSERT INTO orders (
			purchaser_id, event_id, order_type, quantity,
			ticket_face_value_total, platform_fee_rate, platform_fee, platform_fee_ppn,
			gateway_fee, gateway_fee_ppn, ppn_rate,
			entertainment_tax_rate, entertainment_tax_amount, entertainment_tax_passed_to_buyer,
			gross_amount, net_amount, payment_provider, payment_type,
			status, expires_at, hold_token
		) VALUES (
			$1, $2, $3::order_type, $4,
			$5, $6, $7, $8,
			$9, $10, $11,
			$12, $13, $14,
			$15, $16, $17, $18::payment_method,
			$19::order_status, $20, $21
		) RETURNING id
	`,
		order.PurchaserID, order.EventID, order.OrderType, order.Quantity,
		order.TicketFaceValueTotal, order.PlatformFeeRate, order.PlatformFee, order.PlatformFeePPN,
		order.GatewayFee, order.GatewayFeePPN, order.PPNRate,
		order.EntertainmentTaxRate, order.EntertainmentTaxAmount, order.EntertainmentTaxPassedBuyer,
		order.GrossAmount, order.NetAmount, order.PaymentProvider, order.PaymentType,
		order.Status, order.ExpiresAt, holdTok,
	).Scan(&order.ID)
	if err != nil {
		if strings.Contains(err.Error(), "idx_orders_hold_token_unique") || strings.Contains(err.Error(), "SQLSTATE 23505") {
			return ErrOrderConflict
		}
		return err
	}

	for _, item := range items {
		subtotal := item.UnitPrice * float64(item.Quantity)
		var orderItemID int
		err = tx.QueryRowContext(ctx, `
			INSERT INTO order_items (order_id, ticket_tier_id, quantity, unit_price, subtotal)
			VALUES ($1, $2, $3, $4, $5)
			RETURNING id
		`, order.ID, item.TicketTierID, item.Quantity, item.UnitPrice, subtotal).Scan(&orderItemID)
		if err != nil {
			return fmt.Errorf("failed to insert order_item: %w", err)
		}

		for _, esmID := range item.SeatMatrixIDs {
			_, err = tx.ExecContext(ctx, `
				INSERT INTO order_item_seats (order_id, order_item_id, ticket_tier_id, event_seats_matrix_id)
				VALUES ($1, $2, $3, $4)
			`, order.ID, orderItemID, item.TicketTierID, esmID)
			if err != nil {
				return fmt.Errorf("failed to insert order_item_seat: %w", err)
			}
		}
	}

	return tx.Commit()
}

func (r *PostgresRepository) UpdateOrderSnapToken(ctx context.Context, orderID string, snapToken string, redirectURL string) error {
	_, err := r.db.ExecContext(ctx, `
		UPDATE orders
		SET snap_token = $1, snap_redirect_url = $2, updated_at = NOW()
		WHERE id = $3
	`, snapToken, redirectURL, orderID)
	return err
}

func (r *PostgresRepository) DeletePendingOrder(ctx context.Context, orderID string) error {
	_, err := r.db.ExecContext(ctx, `
		DELETE FROM orders WHERE id = $1 AND status = 'pending'
	`, orderID)
	return err
}

// SettleOrderPaid atomically marks an order paid, transitions reserved seats
// to 'sold', increments ticket_tiers.tickets_sold, and issues 1 ticket per
// seat or GA unit with a CSPRNG Base32 TOTP secret_key.
//
// Idempotent: repeated calls for an already-paid order return (false, nil).
// Orders already flagged 'refund_pending' or 'refunded' also return (false, nil):
// staff are refunding them, so tickets must never be issued afterwards.
// A late settlement is accepted for 'pending', 'expired' and 'failed' orders
// (Snap lets a buyer retry after a denial under the same order id).
func (r *PostgresRepository) SettleOrderPaid(ctx context.Context, orderID string, externalTransactionID string) (bool, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	var purchaserID, eventID int
	var currentStatus, holdToken string
	err = tx.QueryRowContext(ctx, `
		SELECT purchaser_id, event_id, status::text, COALESCE(hold_token, '')
		FROM orders
		WHERE id = $1
		FOR UPDATE
	`, orderID).Scan(&purchaserID, &eventID, &currentStatus, &holdToken)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrOrderNotFound
	}
	if err != nil {
		return false, err
	}

	if currentStatus == "refund_pending" || currentStatus == "refunded" {
		return false, nil
	}
	if currentStatus == "paid" {
		var existing int
		_ = tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM tickets WHERE order_id = $1`, orderID).Scan(&existing)
		if existing > 0 {
			if err := tx.Commit(); err != nil {
				return false, err
			}
			return false, nil
		}
	} else if currentStatus != "pending" && currentStatus != "expired" && currentStatus != "failed" {
		return false, fmt.Errorf("cannot settle order %s in status %s", orderID, currentStatus)
	}

	// Load order items and seat assignments
	type dbOrderItem struct {
		ID           int
		TicketTierID int
		Quantity     int
		UnitPrice    float64
		SeatIDs      []int
	}
	itemRows, err := tx.QueryContext(ctx, `
		SELECT id, ticket_tier_id, quantity, unit_price
		FROM order_items
		WHERE order_id = $1
		ORDER BY id ASC
	`, orderID)
	if err != nil {
		return false, err
	}
	var items []dbOrderItem
	itemIdx := map[int]int{}
	for itemRows.Next() {
		var it dbOrderItem
		if err := itemRows.Scan(&it.ID, &it.TicketTierID, &it.Quantity, &it.UnitPrice); err != nil {
			itemRows.Close()
			return false, err
		}
		itemIdx[it.ID] = len(items)
		items = append(items, it)
	}
	itemRows.Close()
	if err := itemRows.Err(); err != nil {
		return false, err
	}

	seatRows, err := tx.QueryContext(ctx, `
		SELECT order_item_id, event_seats_matrix_id
		FROM order_item_seats
		WHERE order_id = $1
		ORDER BY id ASC
	`, orderID)
	if err != nil {
		return false, err
	}
	var allSeatMatrixIDs []int
	for seatRows.Next() {
		var orderItemID, esmID int
		if err := seatRows.Scan(&orderItemID, &esmID); err != nil {
			seatRows.Close()
			return false, err
		}
		if idx, ok := itemIdx[orderItemID]; ok {
			items[idx].SeatIDs = append(items[idx].SeatIDs, esmID)
		}
		allSeatMatrixIDs = append(allSeatMatrixIDs, esmID)
	}
	seatRows.Close()
	if err := seatRows.Err(); err != nil {
		return false, err
	}

	// Transition assigned seats to 'sold' BEFORE minting tickets so late
	// webhooks after hold expiry can never double-sell a seat.
	if len(allSeatMatrixIDs) > 0 {
		res, err := tx.ExecContext(ctx, `
			UPDATE event_seats_matrix
			SET current_state = 'sold'::event_seat_state
			WHERE id = ANY($1::int[]) AND current_state = 'available'::event_seat_state
		`, intArrayLiteral(allSeatMatrixIDs))
		if err != nil {
			return false, fmt.Errorf("failed to mark seats sold: %w", err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		if affected != int64(len(allSeatMatrixIDs)) {
			return false, ErrSeatsNoLongerAvail
		}
	}

	// Increment tickets_sold on each purchased tier with allocation_limit guard
	// so late payments after expiry can never oversell past tier capacity.
	for _, it := range items {
		res, err := tx.ExecContext(ctx, `
			UPDATE ticket_tiers
			SET tickets_sold = tickets_sold + $1, updated_at = NOW()
			WHERE id = $2 AND tickets_sold + $1 <= allocation_limit
		`, it.Quantity, it.TicketTierID)
		if err != nil {
			return false, fmt.Errorf("failed to increment tickets_sold for tier %d: %w", it.TicketTierID, err)
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return false, err
		}
		if affected == 0 {
			return false, ErrInsufficientQuota
		}
	}

	// Mark order paid with paid_at = NOW() and NULL-safe external_transaction_id
	_, err = tx.ExecContext(ctx, `
		UPDATE orders
		SET status = 'paid'::order_status,
		    paid_at = COALESCE(paid_at, NOW()),
		    external_transaction_id = COALESCE(NULLIF($2, ''), external_transaction_id),
		    updated_at = NOW()
		WHERE id = $1
	`, orderID, externalTransactionID)
	if err != nil {
		return false, fmt.Errorf("failed to update order to paid: %w", err)
	}

	// Fetch attendee identity from purchaser account
	var email, fullName string
	err = tx.QueryRowContext(ctx, `
		SELECT u.email, COALESCE(NULLIF(up.full_name, ''), 'Ticket Holder')
		FROM users u
		LEFT JOIN user_profiles up ON u.id = up.user_id
		WHERE u.id = $1
	`, purchaserID).Scan(&email, &fullName)
	if err != nil {
		return false, fmt.Errorf("failed to load purchaser profile: %w", err)
	}

	// Mint 1 ticket per seat (assigned) or per unit quantity (GA)
	if len(items) == 0 {
		// Defensive fallback only for legacy pre-0032 pending orders without order_items
		var tierID int
		var unitPrice float64
		var qty int
		err = tx.QueryRowContext(ctx, `
			SELECT COALESCE((SELECT id FROM ticket_tiers WHERE event_id = o.event_id ORDER BY id ASC LIMIT 1), 0),
			       o.ticket_face_value_total,
			       GREATEST(o.quantity, 1)
			FROM orders o WHERE o.id = $1
		`, orderID).Scan(&tierID, &unitPrice, &qty)
		if err != nil || tierID == 0 {
			return false, fmt.Errorf("order %s has no order_items or ticket tier", orderID)
		}
		items = append(items, dbOrderItem{
			TicketTierID: tierID,
			Quantity:     qty,
			UnitPrice:    unitPrice / float64(qty),
		})
	}

	for _, it := range items {
		if len(it.SeatIDs) > 0 {
			for _, esmID := range it.SeatIDs {
				secret, err := generateBase32Secret()
				if err != nil {
					return false, err
				}
				_, err = tx.ExecContext(ctx, `
					INSERT INTO tickets (
						order_id, event_seats_matrix_id, ticket_tier_id,
						attendee_full_name, attendee_email, ticket_status,
						unit_price, secret_key, created_at, updated_at
					) VALUES ($1, $2, $3, $4, $5, 'issued'::ticket_status, $6, $7, NOW(), NOW())
				`, orderID, esmID, it.TicketTierID, fullName, email, it.UnitPrice, secret)
				if err != nil {
					return false, fmt.Errorf("failed to issue seated ticket: %w", err)
				}
			}
		} else {
			for i := 0; i < it.Quantity; i++ {
				secret, err := generateBase32Secret()
				if err != nil {
					return false, err
				}
				_, err = tx.ExecContext(ctx, `
					INSERT INTO tickets (
						order_id, event_seats_matrix_id, ticket_tier_id,
						attendee_full_name, attendee_email, ticket_status,
						unit_price, secret_key, created_at, updated_at
					) VALUES ($1, NULL, $2, $3, $4, 'issued'::ticket_status, $5, $6, NOW(), NOW())
				`, orderID, it.TicketTierID, fullName, email, it.UnitPrice, secret)
				if err != nil {
					return false, fmt.Errorf("failed to issue GA ticket: %w", err)
				}
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return false, err
	}

	// Best-effort Redis hold cleanup AFTER commit:
	// - Seated: remove temporary Redis locks (seats are now 'sold' in Postgres).
	// - GA: delete hold metadata ONLY (do NOT increment capacity back — tickets were sold).
	// - If a late webhook settled an already-'expired' or 'failed' GA order, invalidate the
	//   cached GA counter so Redis re-seeds from authoritative Postgres allocation_limit - tickets_sold.
	if holdToken != "" {
		r.cleanupHoldAfterPaid(ctx, holdToken)
	}
	if (currentStatus == "expired" || currentStatus == "failed") && r.redis != nil {
		for _, it := range items {
			if len(it.SeatIDs) == 0 {
				_ = r.redis.Del(ctx, gaCapacityKey(it.TicketTierID)).Err()
			}
		}
	}

	return true, nil
}

// MarkOrderRefunded marks a paid order refunded, revokes all issued tickets
// so they can no longer pass gate check-in or vault, decrements tickets_sold,
// and clears affected Redis GA counters so capacity re-seeds accurately.
func (r *PostgresRepository) MarkOrderRefunded(ctx context.Context, orderID string, externalTransactionID string) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	var currentStatus string
	err = tx.QueryRowContext(ctx, `
		SELECT status::text FROM orders WHERE id = $1 FOR UPDATE
	`, orderID).Scan(&currentStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrOrderNotFound
	}
	if err != nil {
		return err
	}
	if currentStatus == "refunded" {
		return tx.Commit()
	}
	if currentStatus == "refund_pending" {
		// Never fulfilled: no tickets were issued and tickets_sold was never
		// incremented, so there is nothing to revoke or decrement.
		_, err = tx.ExecContext(ctx, `
			UPDATE orders
			SET status = 'refunded'::order_status,
			    external_transaction_id = COALESCE(NULLIF($2, ''), external_transaction_id),
			    updated_at = NOW()
			WHERE id = $1
		`, orderID, externalTransactionID)
		if err != nil {
			return err
		}
		return tx.Commit()
	}
	if currentStatus != "paid" {
		return nil
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE orders
		SET status = 'refunded'::order_status,
		    external_transaction_id = COALESCE(NULLIF($2, ''), external_transaction_id),
		    updated_at = NOW()
		WHERE id = $1
	`, orderID, externalTransactionID)
	if err != nil {
		return err
	}

	_, err = tx.ExecContext(ctx, `
		UPDATE tickets
		SET ticket_status = 'refunded'::ticket_status, updated_at = NOW()
		WHERE order_id = $1 AND ticket_status <> 'refunded'::ticket_status
	`, orderID)
	if err != nil {
		return err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT ticket_tier_id, quantity FROM order_items WHERE order_id = $1
	`, orderID)
	if err != nil {
		return err
	}
	type tierQty struct {
		tierID int
		qty    int
	}
	var tierDeltas []tierQty
	for rows.Next() {
		var td tierQty
		if err := rows.Scan(&td.tierID, &td.qty); err != nil {
			rows.Close()
			return err
		}
		tierDeltas = append(tierDeltas, td)
	}
	rows.Close()

	for _, td := range tierDeltas {
		_, err = tx.ExecContext(ctx, `
			UPDATE ticket_tiers
			SET tickets_sold = GREATEST(tickets_sold - $1, 0), updated_at = NOW()
			WHERE id = $2
		`, td.qty, td.tierID)
		if err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}

	if r.redis != nil {
		for _, td := range tierDeltas {
			_ = r.redis.Del(ctx, gaCapacityKey(td.tierID)).Err()
		}
	}
	return nil
}

// MarkOrderTerminal transitions a still-'pending' order to 'expired' or
// 'failed', never overwriting an already-'paid' order, and releases any
// remaining Redis hold inventory back to the pool.
func (r *PostgresRepository) MarkOrderTerminal(ctx context.Context, orderID string, status string, externalTransactionID string) error {
	var holdToken string
	err := r.db.QueryRowContext(ctx, `
		UPDATE orders
		SET status = $1::order_status,
		    external_transaction_id = COALESCE(NULLIF($2, ''), external_transaction_id),
		    updated_at = NOW()
		WHERE id = $3 AND status = 'pending'::order_status
		RETURNING COALESCE(hold_token, '')
	`, status, externalTransactionID, orderID).Scan(&holdToken)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	if holdToken != "" {
		r.releaseHoldAfterFailure(ctx, holdToken)
	}
	return nil
}

// MarkOrderRefundPending flags an order whose payment was confirmed by the
// gateway but whose seats or quota are already gone, so staff refund it by
// hand. Returns flagged=false when the order is not in a state that can be
// flagged (already paid, refund_pending, refunded, or unknown).
func (r *PostgresRepository) MarkOrderRefundPending(ctx context.Context, orderID string, externalTransactionID string) (bool, error) {
	var holdToken string
	err := r.db.QueryRowContext(ctx, `
		UPDATE orders
		SET status = 'refund_pending'::order_status,
		    paid_at = COALESCE(paid_at, NOW()),
		    external_transaction_id = COALESCE(NULLIF($2, ''), external_transaction_id),
		    updated_at = NOW()
		WHERE id = $1 AND status IN ('pending'::order_status, 'expired'::order_status, 'failed'::order_status)
		RETURNING COALESCE(hold_token, '')
	`, orderID, externalTransactionID).Scan(&holdToken)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}

	if holdToken != "" {
		r.releaseHoldAfterFailure(ctx, holdToken)
	}
	return true, nil
}

func (r *PostgresRepository) cleanupHoldAfterPaid(ctx context.Context, holdToken string) {
	if r.redis == nil || holdToken == "" {
		return
	}
	raw, err := r.redis.Get(ctx, holdKey(holdToken)).Bytes()
	if err == nil {
		var meta holdMetadata
		if json.Unmarshal(raw, &meta) == nil && len(meta.SeatIDs) > 0 {
			for _, seatID := range meta.SeatIDs {
				_ = releaseSeatIfMatchScript.Run(ctx, r.redis, []string{seatLockKey(meta.EventID, seatID)}, holdToken).Err()
			}
		}
	}
	_ = r.redis.Del(ctx, holdKey(holdToken)).Err()
}

func (r *PostgresRepository) releaseHoldAfterFailure(ctx context.Context, holdToken string) {
	if r.redis == nil || holdToken == "" {
		return
	}
	raw, err := r.redis.Get(ctx, holdKey(holdToken)).Bytes()
	if err != nil {
		return
	}
	var meta holdMetadata
	if json.Unmarshal(raw, &meta) != nil {
		return
	}
	// Atomically delete hold metadata first so a concurrent release cannot double-increment GA capacity.
	deleted, err := r.redis.Del(ctx, holdKey(holdToken)).Result()
	if err != nil || deleted == 0 {
		return
	}
	if len(meta.SeatIDs) > 0 {
		for _, seatID := range meta.SeatIDs {
			_ = releaseSeatIfMatchScript.Run(ctx, r.redis, []string{seatLockKey(meta.EventID, seatID)}, holdToken).Err()
		}
	} else if meta.TicketTierID > 0 && meta.Quantity > 0 {
		_ = r.redis.IncrBy(ctx, gaCapacityKey(meta.TicketTierID), int64(meta.Quantity)).Err()
	}
}

func (r *PostgresRepository) GetOrderByID(ctx context.Context, orderID string) (*Order, error) {
	order := &Order{}
	var extTxID, holdTok, snapTok sql.NullString
	var paidAt sql.NullTime
	query := `
		SELECT id, purchaser_id, event_id, order_type::text, quantity,
		       gross_amount, net_amount, status::text, payment_provider,
		       external_transaction_id, hold_token, snap_token, expires_at, paid_at
		FROM orders
		WHERE id = $1
	`
	err := r.db.QueryRowContext(ctx, query, orderID).Scan(
		&order.ID, &order.PurchaserID, &order.EventID, &order.OrderType, &order.Quantity,
		&order.GrossAmount, &order.NetAmount, &order.Status, &order.PaymentProvider,
		&extTxID, &holdTok, &snapTok, &order.ExpiresAt, &paidAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	if extTxID.Valid {
		order.ExternalTransactionID = extTxID.String
	}
	if holdTok.Valid {
		order.HoldToken = holdTok.String
	}
	if snapTok.Valid {
		order.SnapToken = snapTok.String
	}
	if paidAt.Valid {
		order.PaidAt = &paidAt.Time
	}
	return order, nil
}

func (r *PostgresRepository) GetOrderStatusWithTickets(ctx context.Context, orderID string, userID int) (*OrderStatusResponse, error) {
	resp := &OrderStatusResponse{
		Tickets: []OrderTicketDTO{},
	}
	var eventStart, eventEnd, expiresAt, paidAt sql.NullTime
	var snapToken sql.NullString
	err := r.db.QueryRowContext(ctx, `
		SELECT o.id::text, o.event_id, COALESCE(e.event_name, 'CrowdFlow Event'),
		       e.event_start, e.event_end,
		       COALESCE(v.name, ''), COALESCE(v.city, ''), COALESCE(e.cover_image_url, ''),
		       o.status::text, o.gross_amount, o.net_amount, o.quantity,
		       u.email, o.snap_token, o.expires_at, o.paid_at
		FROM orders o
		JOIN users u ON u.id = o.purchaser_id
		LEFT JOIN events e ON e.id = o.event_id
		LEFT JOIN venues v ON v.id = e.venue_id
		WHERE o.id = $1 AND o.purchaser_id = $2
	`, orderID, userID).Scan(
		&resp.OrderID, &resp.EventID, &resp.EventTitle,
		&eventStart, &eventEnd,
		&resp.VenueName, &resp.VenueCity, &resp.CoverImageURL,
		&resp.Status, &resp.GrossAmount, &resp.NetAmount, &resp.Quantity,
		&resp.PurchaserEmail, &snapToken, &expiresAt, &paidAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrOrderNotFound
	}
	if err != nil {
		return nil, err
	}
	if eventStart.Valid {
		resp.EventStart = &eventStart.Time
	}
	if eventEnd.Valid {
		resp.EventEnd = &eventEnd.Time
	}
	if expiresAt.Valid {
		resp.ExpiresAt = &expiresAt.Time
	}
	if paidAt.Valid {
		resp.PaidAt = &paidAt.Time
	}
	if resp.Status == "pending" && snapToken.Valid {
		resp.SnapToken = snapToken.String
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT t.id::text, t.order_id::text, tt.event_id,
		       COALESCE(e.event_name, 'CrowdFlow Event'),
		       t.ticket_tier_id, tt.name,
		       t.attendee_full_name, t.attendee_email,
		       t.ticket_status::text,
		       COALESCE('Row ' || s.row_number || ' Seat ' || s.seat_number, 'General Admission'),
		       COALESCE(s.row_number, ''), COALESCE(s.seat_number, ''),
		       t.unit_price,
		       e.event_start, e.event_end,
		       COALESCE(v.name, ''), COALESCE(v.city, ''), COALESCE(e.cover_image_url, '')
		FROM tickets t
		JOIN ticket_tiers tt ON tt.id = t.ticket_tier_id
		LEFT JOIN events e ON e.id = tt.event_id
		LEFT JOIN venues v ON v.id = e.venue_id
		LEFT JOIN event_seats_matrix esm ON esm.id = t.event_seats_matrix_id
		LEFT JOIN seats s ON s.id = esm.seat_id
		WHERE t.order_id = $1
		ORDER BY t.created_at ASC, t.id ASC
	`, orderID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var t OrderTicketDTO
		var tStart, tEnd sql.NullTime
		if err := rows.Scan(
			&t.ID, &t.OrderID, &t.EventID, &t.EventName,
			&t.TicketTierID, &t.TierName,
			&t.AttendeeFullName, &t.AttendeeEmail,
			&t.TicketStatus, &t.SeatLabel,
			&t.Row, &t.SeatNumber,
			&t.UnitPrice,
			&tStart, &tEnd,
			&t.VenueName, &t.VenueCity, &t.CoverImageURL,
		); err != nil {
			return nil, err
		}
		if tStart.Valid {
			t.EventStart = &tStart.Time
		}
		if tEnd.Valid {
			t.EventEnd = &tEnd.Time
		}
		resp.Tickets = append(resp.Tickets, t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	return resp, nil
}

func (r *PostgresRepository) GetOrderDetailsForMail(ctx context.Context, orderID string) (*OrderMailDetails, error) {
	details := &OrderMailDetails{TicketCode: orderID}
	query := `
		SELECT 
			u.email,
			e.event_name,
			TO_CHAR(e.event_start, 'DD Month YYYY') || COALESCE(' • ' || NULLIF(v.name, ''), ''),
			COALESCE((SELECT string_agg(DISTINCT tt.name, ', ') FROM tickets t JOIN ticket_tiers tt ON t.ticket_tier_id = tt.id WHERE t.order_id = $1), 'General Admission')
		FROM orders o
		JOIN users u ON o.purchaser_id = u.id
		JOIN events e ON o.event_id = e.id
		LEFT JOIN venues v ON e.venue_id = v.id
		WHERE o.id = $1
	`
	err := r.db.QueryRowContext(ctx, query, orderID).Scan(
		&details.PurchaserEmail,
		&details.EventTitle,
		&details.DateVenue,
		&details.TicketTier,
	)
	if err != nil {
		return nil, err
	}
	return details, nil
}

func (r *PostgresRepository) GetUserForPayment(ctx context.Context, userID int) (string, string, error) {
	var email, fullName string
	query := `
		SELECT u.email, COALESCE(NULLIF(up.full_name, ''), 'Ticket Purchaser')
		FROM users u
		LEFT JOIN user_profiles up ON u.id = up.user_id
		WHERE u.id = $1
	`
	err := r.db.QueryRowContext(ctx, query, userID).Scan(&email, &fullName)
	if err != nil {
		return "", "", err
	}
	return email, fullName, nil
}
