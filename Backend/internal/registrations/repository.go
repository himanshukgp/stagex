package registrations

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/refundpolicy"
)

// Repository resolves entry contexts and persists registration drafts.
type Repository interface {
	// LoadEntryContext resolves a person (family-scoped) and an event category
	// into the data needed for eligibility + pricing. Returns nil if either the
	// person or the event category does not exist / is not owned by the family.
	LoadEntryContext(ctx context.Context, familyID, personID, eventCategoryID string) (*entryContext, error)
	// WithEventLock runs fn in ONE transaction that holds the event's capacity
	// lock (stagex_lock_event_capacity). Every path that changes an event's
	// occupancy takes the same lock, so the check-then-insert inside fn cannot
	// race another buyer, a settling payment or an offline entry.
	WithEventLock(ctx context.Context, familyID, eventID string, fn func(DraftStore) error) error
	// Discard abandons the family's unpaid draft. Idempotent; 404 for a
	// registration that is not this family's, 409 for one that is not a draft.
	Discard(ctx context.Context, familyID, regID string) (string, error)
	// Cancel cancels the family's PAID registration if CanCancel allows it
	// (judged under the event lock and the row lock, at the database clock),
	// releases its places once and records the refund owed and the policy
	// decision. 404 for another family's registration.
	Cancel(ctx context.Context, familyID, regID string, req CancelRequest, now time.Time) (*Cancellation, error)
}

// DraftStore is the transaction-scoped view WithEventLock hands to the
// service. It is scoped to one family and one event.
type DraftStore interface {
	// ActiveDrafts lists the family's unexpired drafts for the event, newest
	// first, with their entries.
	ActiveDrafts(ctx context.Context) ([]Registration, error)
	// Discard marks drafts abandoned; their places are released at once.
	Discard(ctx context.Context, ids []string) error
	// Conflict names the first requested entry whose person already holds an
	// active (paid or unexpired draft) entry in that category, or "".
	Conflict(ctx context.Context, entries []Entry) (string, error)
	// Claim reports whether the event has room for n more entries.
	Claim(ctx context.Context, n int) (bool, error)
	// Insert persists a new draft that expires ttl from now (database clock).
	Insert(ctx context.Context, reg *Registration, ttl time.Duration) error
}

type pgRepository struct{ pool *pgxpool.Pool }

// NewPgRepository builds a Postgres registrations repository.
func NewPgRepository(pool *pgxpool.Pool) Repository { return &pgRepository{pool} }

func (r *pgRepository) LoadEntryContext(ctx context.Context, familyID, personID, eventCategoryID string) (*entryContext, error) {
	row := r.pool.QueryRow(ctx, `
		SELECT p.id, p.name, p.dob,
		       ec.id, c.name, ec.event_id, ab.min_age, ab.max_age, ec.fee
		FROM people p
		CROSS JOIN event_categories ec
		JOIN admin_categories c ON c.id = ec.category_id
		JOIN admin_age_bands ab ON ab.id = ec.age_band_id
		WHERE p.id = $1 AND p.family_id = $2 AND ec.id = $3 AND p.deleted_at IS NULL`,
		personID, familyID, eventCategoryID)
	var e entryContext
	if err := row.Scan(&e.PersonID, &e.PersonName, &e.PersonDOB,
		&e.EventCatID, &e.CategoryName, &e.EventID, &e.MinAge, &e.MaxAge, &e.Fee); err != nil {
		if err == pgx.ErrNoRows {
			return nil, nil
		}
		return nil, err
	}
	return &e, nil
}

func (r *pgRepository) WithEventLock(ctx context.Context, familyID, eventID string, fn func(DraftStore) error) error {
	return pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT stagex_lock_event_capacity($1)`, eventID); err != nil {
			return err
		}
		return fn(&pgDraftStore{tx: tx, familyID: familyID, eventID: eventID})
	})
}

func (r *pgRepository) Discard(ctx context.Context, familyID, regID string) (string, error) {
	var eventID string
	err := r.pool.QueryRow(ctx, `SELECT event_id FROM registrations WHERE id=$1 AND family_id=$2`, regID, familyID).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", httpx.ErrNotFound("registration not found")
	}
	if err != nil {
		return "", err
	}
	status := ""
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		// Event lock first, then the row: the same order as settling a payment.
		if _, err := tx.Exec(ctx, `SELECT stagex_lock_event_capacity($1)`, eventID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT status FROM registrations WHERE id=$1 FOR UPDATE`, regID).Scan(&status); err != nil {
			return err
		}
		switch status {
		case "discarded":
			return nil
		case "pending", "held":
			status = "discarded"
			_, err := tx.Exec(ctx, `UPDATE registrations SET status='discarded', updated_at=now() WHERE id=$1`, regID)
			return err
		default:
			return httpx.NewError(409, "not_a_draft", "only an unpaid registration can be discarded")
		}
	})
	return status, err
}

func (r *pgRepository) Cancel(ctx context.Context, familyID, regID string, req CancelRequest, _ time.Time) (*Cancellation, error) {
	var eventID string
	err := r.pool.QueryRow(ctx, `SELECT event_id FROM registrations WHERE id=$1 AND family_id=$2`, regID, familyID).Scan(&eventID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound("registration not found")
	}
	if err != nil {
		return nil, err
	}
	out := &Cancellation{RegistrationID: regID}
	err = pgx.BeginFunc(ctx, r.pool, func(tx pgx.Tx) error {
		// Event lock first, then the row: the order every settle and draft
		// path uses, so a capture racing this cancel is decided strictly
		// before or after it (after: the capture is filed for refund).
		if _, err := tx.Exec(ctx, `SELECT stagex_lock_event_capacity($1)`, eventID); err != nil {
			return err
		}
		// The request is judged at the DATABASE clock, the same clock that
		// stamped paid_at, so the 48-hour boundary cannot drift with the API
		// host's clock.
		var st CancelState
		var version *string
		var window *int
		var dbNow time.Time
		if err := tx.QueryRow(ctx, `SELECT status, paid_at, refund_policy, refund_window_hours, now()
			FROM registrations WHERE id=$1 FOR UPDATE`, regID).Scan(&st.Status, &st.PaidAt, &version, &window, &dbNow); err != nil {
			return err
		}
		if version != nil && window != nil {
			st.Terms = refundpolicy.Terms{Version: *version, WindowHours: *window}
		}
		ok, _, why := CanCancel(st, dbNow)
		if !ok {
			return httpx.NewError(409, "cannot_cancel", why)
		}
		decision, err := refundpolicy.Decide(refundpolicy.Request{Terms: st.Terms, PaidAt: *st.PaidAt,
			RequestedAt: dbNow, Basis: refundpolicy.BasisCustomerRequest})
		if err != nil || !decision.Refundable {
			// CanCancel admitted it, so this cannot happen; refuse rather than
			// cancel a place without the refund the family was promised.
			return httpx.NewError(409, "cannot_cancel", "the refund window has closed; please contact support")
		}
		var captured float64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount),0) FROM payments WHERE registration_id=$1 AND status='success'`,
			regID).Scan(&captured); err != nil {
			return err
		}
		out.RefundStatus, out.RefundAmount = RefundFor(captured)
		out.Decision = decision.Explanation
		if err := tx.QueryRow(ctx, `
			UPDATE registrations SET status='cancelled', cancelled_at=now(), cancelled_by='family',
			       cancel_reason=$2, cancel_note=$3, refund_status=$4, refund_amount=$5,
			       refund_requested_at=now(), refund_request_channel='self_service',
			       refund_basis='customer_request', refund_decision=$6, updated_at=now()
			WHERE id=$1 RETURNING status, cancelled_at`,
			regID, req.Reason, req.Note, out.RefundStatus, out.RefundAmount, decision.Explanation).Scan(&out.Status, &out.CancelledAt); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE entries SET status='cancelled', updated_at=now() WHERE registration_id=$1 AND status='active'`, regID)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

type pgDraftStore struct {
	tx                pgx.Tx
	familyID, eventID string
}

func (s *pgDraftStore) ActiveDrafts(ctx context.Context) ([]Registration, error) {
	rows, err := s.tx.Query(ctx, `
		SELECT id, status, COALESCE(coupon_code,''), subtotal, discount, total, expires_at, created_at
		FROM registrations
		WHERE family_id=$1 AND event_id=$2 AND status IN ('pending','held') AND expires_at > now()
		ORDER BY created_at DESC
		FOR UPDATE`, s.familyID, s.eventID)
	if err != nil {
		return nil, err
	}
	drafts, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Registration, error) {
		reg := Registration{FamilyID: s.familyID, EventID: s.eventID, Entries: []Entry{}}
		err := row.Scan(&reg.ID, &reg.Status, &reg.CouponCode, &reg.Subtotal, &reg.Discount, &reg.Total, &reg.ExpiresAt, &reg.CreatedAt)
		return reg, err
	})
	if err != nil || len(drafts) == 0 {
		return drafts, err
	}
	ids := make([]string, len(drafts))
	index := map[string]int{}
	for i, d := range drafts {
		ids[i] = d.ID
		index[d.ID] = i
	}
	rows, err = s.tx.Query(ctx, `
		SELECT en.registration_id, en.id, en.person_id, p.name, en.event_category_id, c.name, en.entry_code, ec.fee
		FROM entries en
		JOIN people p ON p.id = en.person_id
		JOIN event_categories ec ON ec.id = en.event_category_id
		JOIN admin_categories c ON c.id = ec.category_id
		WHERE en.registration_id = ANY($1::uuid[]) AND en.status = 'active'
		ORDER BY en.created_at`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var regID string
		var en Entry
		if err := rows.Scan(&regID, &en.ID, &en.PersonID, &en.PersonName, &en.EventCategoryID, &en.CategoryName, &en.EntryCode, &en.Fee); err != nil {
			return nil, err
		}
		drafts[index[regID]].Entries = append(drafts[index[regID]].Entries, en)
	}
	return drafts, rows.Err()
}

func (s *pgDraftStore) Discard(ctx context.Context, ids []string) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.tx.Exec(ctx, `UPDATE registrations SET status='discarded', updated_at=now()
		WHERE id = ANY($1::uuid[]) AND status IN ('pending','held')`, ids)
	return err
}

func (s *pgDraftStore) Conflict(ctx context.Context, entries []Entry) (string, error) {
	people := make([]string, len(entries))
	cats := make([]string, len(entries))
	for i, en := range entries {
		people[i], cats[i] = en.PersonID, en.EventCategoryID
	}
	var clash string
	err := s.tx.QueryRow(ctx, `
		SELECT p.name || ' is already registered for ' || c.name
		FROM entries en
		JOIN registrations r ON r.id = en.registration_id
		JOIN people p ON p.id = en.person_id
		JOIN event_categories ec ON ec.id = en.event_category_id
		JOIN admin_categories c ON c.id = ec.category_id
		WHERE en.status = 'active'
		  AND (r.status = 'paid' OR (r.status IN ('pending','held') AND r.expires_at > now()))
		  AND (en.person_id, en.event_category_id) IN (SELECT * FROM unnest($1::uuid[], $2::uuid[]))
		LIMIT 1`, people, cats).Scan(&clash)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return clash, err
}

func (s *pgDraftStore) Claim(ctx context.Context, n int) (bool, error) {
	var ok bool
	err := s.tx.QueryRow(ctx, `SELECT stagex_claim_capacity($1,$2)`, s.eventID, n).Scan(&ok)
	return ok, err
}

func (s *pgDraftStore) Insert(ctx context.Context, reg *Registration, ttl time.Duration) error {
	if err := s.tx.QueryRow(ctx, `
		INSERT INTO registrations (family_id, event_id, status, coupon_code, subtotal, discount, total, expires_at)
		VALUES ($1,$2,'pending',NULLIF($3,''),$4,$5,$6, now() + make_interval(secs => $7))
		RETURNING id, created_at, expires_at`,
		reg.FamilyID, reg.EventID, reg.CouponCode, reg.Subtotal, reg.Discount, reg.Total, ttl.Seconds(),
	).Scan(&reg.ID, &reg.CreatedAt, &reg.ExpiresAt); err != nil {
		return err
	}
	for i := range reg.Entries {
		en := &reg.Entries[i]
		if err := s.tx.QueryRow(ctx, `
			INSERT INTO entries (registration_id, person_id, event_category_id, entry_code)
			VALUES ($1,$2,$3,$4)
			RETURNING id`,
			reg.ID, en.PersonID, en.EventCategoryID, en.EntryCode,
		).Scan(&en.ID); err != nil {
			return err
		}
	}
	return nil
}
