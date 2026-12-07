-- Captured money that StageX could not turn into a registration or a booking.
--
-- Examples: a second payment captured against an order that was already paid,
-- a capture that lands after the purchase was cancelled, or a late capture
-- after the seats were resold. The gateway keeps the money either way, so each
-- case becomes ONE row here for Ops to refund and reconcile against the
-- Razorpay Dashboard. Rows are never deleted.
--
-- purchase_id and family_id deliberately carry no foreign keys: this is
-- financial history and must outlive any later deletion of the purchase.
-- payment_id is UNIQUE so a redelivered webhook or a replayed browser callback
-- can never file the same payment twice.
--
-- Created on the participant side (not AdminBackend) because both services use
-- it: the participant API files exceptions and the admin API resolves them.
CREATE TABLE IF NOT EXISTS payment_exceptions (
    id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    purchase_kind   TEXT NOT NULL CHECK (purchase_kind IN ('registration', 'booking')),
    purchase_id     UUID NOT NULL,
    family_id       UUID NOT NULL,
    provider        TEXT NOT NULL DEFAULT 'razorpay',
    order_ref       TEXT NOT NULL,
    payment_id      TEXT NOT NULL UNIQUE,
    amount          NUMERIC(12,2) NOT NULL,
    reason          TEXT NOT NULL,
    -- refund_due  money is owed back and nobody has acted yet
    -- refunded    Ops refunded it (refund_ref holds the gateway refund id)
    -- resolved    closed without a refund, with a note saying why
    status          TEXT NOT NULL DEFAULT 'refund_due'
                    CHECK (status IN ('refund_due', 'refunded', 'resolved')),
    refund_ref      TEXT NOT NULL DEFAULT '',
    resolution_note TEXT NOT NULL DEFAULT '',
    resolved_by     TEXT NOT NULL DEFAULT '',
    resolved_at     TIMESTAMPTZ,
    created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_payment_exceptions_open ON payment_exceptions(status, created_at DESC);
CREATE INDEX IF NOT EXISTS idx_payment_exceptions_order ON payment_exceptions(order_ref);
CREATE INDEX IF NOT EXISTS idx_payment_exceptions_purchase ON payment_exceptions(purchase_kind, purchase_id);
