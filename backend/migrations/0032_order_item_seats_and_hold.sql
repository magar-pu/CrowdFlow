-- Migration: 0032_order_item_seats_and_hold.sql
-- Binds orders 1:1 to booking hold_tokens, persists per-seat assignments in
-- order_item_seats for multi-seat orders, caches Snap tokens for safe retry,
-- and prevents double-issuance of active tickets on the same seat.

BEGIN;

-- 1. Bind orders to booking hold_token (1:1) and store Snap token for safe idempotent retry
ALTER TABLE orders ADD COLUMN IF NOT EXISTS hold_token VARCHAR(128);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS snap_token VARCHAR(255);
ALTER TABLE orders ADD COLUMN IF NOT EXISTS snap_redirect_url TEXT;

CREATE UNIQUE INDEX IF NOT EXISTS idx_orders_hold_token_unique
    ON orders(hold_token)
    WHERE hold_token IS NOT NULL;

-- 2. Persist exact event_seats_matrix rows reserved by each order item
CREATE TABLE IF NOT EXISTS order_item_seats (
    id SERIAL PRIMARY KEY,
    order_id UUID NOT NULL REFERENCES orders(id) ON DELETE CASCADE,
    order_item_id INT NOT NULL REFERENCES order_items(id) ON DELETE CASCADE,
    ticket_tier_id INT NOT NULL REFERENCES ticket_tiers(id),
    event_seats_matrix_id INT NOT NULL REFERENCES event_seats_matrix(id),
    created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE (order_id, event_seats_matrix_id)
);

CREATE INDEX IF NOT EXISTS idx_order_item_seats_order_id
    ON order_item_seats(order_id);

-- 3. Guarantee no two active tickets can occupy the same event seat
CREATE UNIQUE INDEX IF NOT EXISTS idx_tickets_active_seat_unique
    ON tickets(event_seats_matrix_id)
    WHERE event_seats_matrix_id IS NOT NULL
      AND ticket_status NOT IN ('cancelled', 'refunded', 'expired');

COMMIT;
