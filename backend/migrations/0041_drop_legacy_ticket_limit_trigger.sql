-- Migration 0041: drop the legacy per-tier ticket limit trigger
--
-- Migration 0030 replaced the per-tier cap (ticket_tiers.max_ticket_per_user)
-- with events.max_tickets_per_order, a per-order total enforced in
-- booking.CreateHold. The trigger trg_check_ticket_limit on tickets, which
-- calls check_ticket_limit_per_user(), was missed and kept enforcing the old
-- cap at ticket-insert time. That happens AFTER payment, so SettleOrderPaid
-- rolled back, the order stayed pending, and a paid buyer got no ticket.
--
-- The column ticket_tiers.max_ticket_per_user is left in place, as 0030
-- intended. No replacement limit is added.
--
-- Numbered 0041 because 0033-0040 are used on other branches.

BEGIN;

DROP TRIGGER IF EXISTS trg_check_ticket_limit ON tickets;
DROP FUNCTION IF EXISTS check_ticket_limit_per_user();

COMMIT;
