-- Migration 0042: add 'refund_pending' to order_status
--
-- When Midtrans confirms a payment but the seat or GA quota has already been
-- resold (hold expired, inventory released), SettleOrderPaid cannot issue
-- tickets. The money has been taken, so the order is flagged 'refund_pending'
-- for staff to refund by hand instead of staying pending/expired unnoticed.
--
-- A new enum value cannot be used in the transaction that adds it, so this
-- file contains nothing else.

BEGIN;

ALTER TYPE public.order_status ADD VALUE IF NOT EXISTS 'refund_pending';

COMMIT;
