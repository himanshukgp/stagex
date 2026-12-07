-- =============================================================================
-- Migration 013: the client's Cancellation & Refund Policy, applied to
-- registrations and seat bookings
--
-- Source: "IIG StageX Cancellation & Refund Policy", supplied by the client
-- (reviewed 2026-12-07). It replaces the provisional event-day cut-off of
-- migration 012 / checkpoint 3 slice 6:
--
--   §2/§3  a request submitted within 48 hours of the date and time of
--          SUCCESSFUL PAYMENT qualifies for a full refund, subject to
--          verification; later requests generally do not (statutory rights
--          aside);
--   §4     eligibility is judged by when the request was originally SUBMITTED,
--          not when it is reviewed;
--   §7     cancellation by IIG StageX: full refund;
--   §9     a confirmed transaction stays subject to the terms in force AT THE
--          TIME OF PAYMENT.
--
-- §9 is why the policy is data, not a constant: refund_policies holds each
-- published version, and a trigger stamps the version in force onto a
-- registration (status -> 'paid') or booking (status -> 'confirmed') at the
-- moment of payment. Publishing a new policy is a new row; purchases already
-- paid keep the row they were stamped with (version and window are both
-- copied, so editing an old row cannot change a past purchase).
--
-- Purchases paid before the first policy took effect are NOT stamped: no
-- terms were published to them, so the application sends every such request
-- to Ops review instead of guessing.
--
-- Created on the participant side (gotcha: migration ownership): both APIs
-- read these columns, and the trigger must exist before either writes.
-- =============================================================================

CREATE TABLE IF NOT EXISTS refund_policies (
    version        TEXT PRIMARY KEY,
    window_hours   INT NOT NULL CHECK (window_hours > 0),
    effective_from TIMESTAMPTZ NOT NULL,
    source         TEXT NOT NULL
);

-- The effective date is the day the client supplied the policy. The policy
-- itself names no effective date (§9 says one is published with it); the
-- owner confirms the real date before the public page goes live.
INSERT INTO refund_policies (version, window_hours, effective_from, source)
VALUES ('iig-2026-12-07', 48, '2026-12-07 00:00:00+05:30',
        'IIG StageX Cancellation & Refund Policy (client-supplied PDF), sections 2-10')
ON CONFLICT (version) DO NOTHING;

-- What applied at payment, and how each cancellation request was decided.
ALTER TABLE registrations
    ADD COLUMN IF NOT EXISTS paid_at                TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS refund_policy          TEXT,
    ADD COLUMN IF NOT EXISTS refund_window_hours    INT,
    ADD COLUMN IF NOT EXISTS refund_requested_at    TIMESTAMPTZ,   -- when the family ORIGINALLY asked (§4)
    ADD COLUMN IF NOT EXISTS refund_request_channel TEXT NOT NULL DEFAULT '',  -- self_service | email | phone | other
    ADD COLUMN IF NOT EXISTS refund_basis           TEXT NOT NULL DEFAULT '',  -- customer_request | organizer_cancellation | statutory
    ADD COLUMN IF NOT EXISTS refund_decision        TEXT NOT NULL DEFAULT '';  -- the explanation shown to Ops and the family

ALTER TABLE bookings
    ADD COLUMN IF NOT EXISTS refund_policy          TEXT,
    ADD COLUMN IF NOT EXISTS refund_window_hours    INT,
    ADD COLUMN IF NOT EXISTS refund_requested_at    TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS refund_request_channel TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS refund_basis           TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS refund_decision        TEXT NOT NULL DEFAULT '',
    -- bookings.cancelled_by is a role (008 CHECK); this keeps which admin
    -- recorded a support request. Staff-only: never sent to the buyer.
    ADD COLUMN IF NOT EXISTS cancelled_by_admin     TEXT NOT NULL DEFAULT '';

-- Legacy payment time for registrations: the first successful payment's row
-- (payments has no separate settlement time; the order row is the closest
-- record), falling back to the registration's last update. Their policy is
-- left NULL on purpose (see above).
UPDATE registrations r
SET paid_at = COALESCE(
        (SELECT min(p.created_at) FROM payments p WHERE p.registration_id = r.id AND p.status = 'success'),
        r.updated_at)
WHERE r.paid_at IS NULL
  AND (r.status = 'paid'
       OR (r.status = 'cancelled'
           AND EXISTS (SELECT 1 FROM payments p WHERE p.registration_id = r.id AND p.status = 'success')));

-- Stamp the policy in force at payment. Fires on every path that pays:
-- gateway settle, free checkout, late-capture revival and offline desk entry.
CREATE OR REPLACE FUNCTION stagex_stamp_registration_refund_policy() RETURNS trigger AS $$
BEGIN
    IF NEW.status = 'paid' AND NEW.paid_at IS NULL THEN
        NEW.paid_at := now();
        SELECT version, window_hours INTO NEW.refund_policy, NEW.refund_window_hours
        FROM refund_policies WHERE effective_from <= NEW.paid_at
        ORDER BY effective_from DESC LIMIT 1;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_registration_refund_policy ON registrations;
CREATE TRIGGER trg_registration_refund_policy
    BEFORE INSERT OR UPDATE OF status ON registrations
    FOR EACH ROW EXECUTE FUNCTION stagex_stamp_registration_refund_policy();

-- Bookings already record the payment time (confirmed_at, migration 008).
CREATE OR REPLACE FUNCTION stagex_stamp_booking_refund_policy() RETURNS trigger AS $$
BEGIN
    IF NEW.status = 'confirmed' AND NEW.refund_policy IS NULL
       AND (TG_OP = 'INSERT' OR OLD.status IS DISTINCT FROM 'confirmed') THEN
        NEW.confirmed_at := COALESCE(NEW.confirmed_at, now());
        SELECT version, window_hours INTO NEW.refund_policy, NEW.refund_window_hours
        FROM refund_policies WHERE effective_from <= NEW.confirmed_at
        ORDER BY effective_from DESC LIMIT 1;
    END IF;
    RETURN NEW;
END $$ LANGUAGE plpgsql;

DROP TRIGGER IF EXISTS trg_booking_refund_policy ON bookings;
CREATE TRIGGER trg_booking_refund_policy
    BEFORE INSERT OR UPDATE OF status ON bookings
    FOR EACH ROW EXECUTE FUNCTION stagex_stamp_booking_refund_policy();
