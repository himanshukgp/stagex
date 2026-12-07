-- =============================================================================
-- Migration 012: registration cancellation and the refund it owes
-- (gap analysis #6, checkpoint 3 slice 6)
--
-- A paid registration may be cancelled by its family (before the cut-off) or
-- by Ops (any time). Cancelling never deletes anything:
--
--   * registrations.status becomes 'cancelled' and its entries 'cancelled', so
--     v_event_capacity (migration 011), which counts only active entries of
--     paid or live registrations, releases the places exactly once;
--   * who cancelled, when, and why are recorded on the row;
--   * the money owed back is recorded as refund_status = 'pending_offline'
--     with refund_amount = what was actually captured for it. Refunds are
--     made by hand (Razorpay Dashboard or offline), exactly like ticket
--     bookings (migration 008); Ops records completion with the gateway
--     refund reference, and the family sees the same status.
--
-- The columns mirror bookings.refund_* on purpose: one refund vocabulary for
-- both products.
--
-- Created on the participant side because both services write it (gotcha:
-- migration ownership): the participant API cancels, the admin API cancels
-- and records refunds.
--
-- Legacy rows: no code path set registrations to 'cancelled' before this
-- migration; any such row keeps refund_status 'not_applicable' and empty
-- cancellation details, and is reported by the slice 6 audit rather than
-- guessed at here.
-- =============================================================================

ALTER TABLE registrations
    ADD COLUMN IF NOT EXISTS cancelled_at  TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS cancelled_by  TEXT NOT NULL DEFAULT '',   -- 'family' or the admin's email
    ADD COLUMN IF NOT EXISTS cancel_reason TEXT NOT NULL DEFAULT '',   -- closed set, see registrations/cancel.go
    ADD COLUMN IF NOT EXISTS cancel_note   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS refund_status TEXT NOT NULL DEFAULT 'not_applicable'
                             CHECK (refund_status IN ('not_applicable', 'pending_offline', 'completed')),
    ADD COLUMN IF NOT EXISTS refund_amount NUMERIC(12,2) NOT NULL DEFAULT 0,
    ADD COLUMN IF NOT EXISTS refund_ref    TEXT NOT NULL DEFAULT '',   -- gateway refund id or offline receipt
    ADD COLUMN IF NOT EXISTS refund_note   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS refunded_by   TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS refunded_at   TIMESTAMPTZ;

-- The Ops refund queue reads only rows that owe or owed money.
CREATE INDEX IF NOT EXISTS idx_registrations_refunds
    ON registrations (refund_status, cancelled_at DESC)
    WHERE refund_status <> 'not_applicable';
