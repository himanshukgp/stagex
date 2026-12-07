-- Registration drafts, shared event capacity and duplicate-entry auditing.
-- (Gap analysis #4, #5, A1, A2.)
--
-- 1. DRAFTS EXPIRE BY TIME. A pending registration is a payable draft only
--    while expires_at > now(). Like seat holds, expiry is judged by the clock,
--    never by a flag, so nothing has to run for a draft to lapse. Legacy
--    pending/held rows get a deadline derived from their history, which for
--    anything older than a few minutes is already in the past.
ALTER TABLE registrations ADD COLUMN IF NOT EXISTS expires_at TIMESTAMPTZ;
UPDATE registrations
SET expires_at = COALESCE(held_until, created_at + interval '15 minutes')
WHERE status IN ('pending', 'held') AND expires_at IS NULL;
-- A family abandoning a draft marks it 'discarded'; history is kept.
COMMENT ON COLUMN registrations.status IS
  'pending | held (legacy mock retry) | paid | cancelled | discarded; pending/held are active only while expires_at > now()';
CREATE INDEX IF NOT EXISTS idx_registrations_family_event ON registrations(family_id, event_id, status);

-- 2. ONE DEFINITION OF OCCUPANCY. Online drafts, paid online entries and
--    offline (admin-entered) entries all consume the same slots.
--
--    The legacy slots_filled counter was only ever bumped by the admin
--    OFFLINE path (online sales never moved it: gap A1), on top of seeded
--    demo numbers and manual edits. slots_prefilled keeps the part that is
--    NOT an offline entry row, so offline entries are not counted twice. Paid
--    ONLINE entries were missing from the old figure and are now counted:
--    capacity rises by exactly those, which is the A1 fix. From here on
--    slots_filled is no longer written; v_event_capacity is the one source
--    of truth.
ALTER TABLE events ADD COLUMN IF NOT EXISTS slots_prefilled INT NOT NULL DEFAULT 0;
UPDATE events e SET slots_prefilled = GREATEST(e.slots_filled - (
    SELECT count(*) FROM entries en JOIN registrations r ON r.id = en.registration_id
    WHERE r.event_id = e.id AND r.status = 'paid' AND en.status = 'active'
      AND EXISTS (SELECT 1 FROM payments p WHERE p.registration_id = r.id AND p.provider = 'offline')), 0);

CREATE OR REPLACE VIEW v_event_capacity AS
SELECT e.id AS event_id,
       e.slots_total,
       e.slots_prefilled + COALESCE((
           SELECT count(*) FROM entries en JOIN registrations r ON r.id = en.registration_id
           WHERE r.event_id = e.id AND en.status = 'active'
             AND (r.status = 'paid'
                  OR (r.status IN ('pending', 'held') AND r.expires_at > now()))), 0) AS slots_filled
FROM events e;

-- stagex_lock_event_capacity serializes everything that changes an event's
-- occupancy: new drafts, settling or discarding a registration, offline
-- entries and cancellations. Take it BEFORE locking any registration row, so
-- every path acquires locks in the same order (event, then rows) and two
-- paths can never deadlock.
CREATE OR REPLACE FUNCTION stagex_lock_event_capacity(p_event UUID)
RETURNS VOID LANGUAGE sql AS $$
    SELECT pg_advisory_xact_lock(hashtextextended('event-capacity:' || p_event::text, 0));
$$;

-- stagex_claim_capacity is the ONE capacity check, called by the participant
-- API (online drafts) and the admin API (offline entries) inside their own
-- transactions. The per-event advisory lock serializes every claimant, so two
-- buyers racing for the last slot cannot both pass; it is released at commit.
-- slots_total = 0 means "no limit" (events created before capacity mattered).
CREATE OR REPLACE FUNCTION stagex_claim_capacity(p_event UUID, p_needed INT)
RETURNS BOOLEAN LANGUAGE plpgsql AS $$
DECLARE
    v_total INT;
    v_filled INT;
BEGIN
    PERFORM stagex_lock_event_capacity(p_event);
    SELECT slots_total, slots_filled INTO v_total, v_filled FROM v_event_capacity WHERE event_id = p_event;
    IF NOT FOUND THEN
        RETURN FALSE;
    END IF;
    RETURN v_total = 0 OR v_filled + p_needed <= v_total;
END $$;

-- 3. DUPLICATE ENTRIES ARE SURFACED, NOT DELETED. Existing data can already
--    hold the same person twice in one event category (paid history must be
--    preserved), so a hard unique constraint would fail. New duplicates are
--    refused by the participant API under the same capacity lock; legacy ones
--    are listed here for Ops to resolve.
CREATE OR REPLACE VIEW v_registration_conflicts AS
SELECT en.person_id, en.event_category_id, r.event_id,
       array_agg(r.id ORDER BY r.created_at) AS registration_ids,
       array_agg(r.status ORDER BY r.created_at) AS statuses,
       count(*) AS active_entries
FROM entries en JOIN registrations r ON r.id = en.registration_id
WHERE en.status = 'active'
  AND (r.status = 'paid' OR (r.status IN ('pending', 'held') AND r.expires_at > now()))
GROUP BY en.person_id, en.event_category_id, r.event_id
HAVING count(*) > 1;
