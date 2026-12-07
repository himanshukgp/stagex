package operationaladmin

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	platauth "github.com/iig/stagex/adminbackend/internal/platform/auth"
	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// Registration refunds and conflicts: Operational Admin (gap analysis #6).
//
// A cancelled paid registration owes its captured amount back
// (refund_status = pending_offline, migration 012). This queue is where Ops
// finds it by family phone, Razorpay order or payment id, or registration id;
// refunds it by hand; and records the refund reference. The family sees the
// same status on My Events. Nothing here deletes a row.
//
// Ops may also cancel a paid registration at any time (the family's own
// cut-off does not bind Ops), e.g. before removing a participant.
//
// Conflicts lists active duplicate person/category entries that predate the
// uniqueness rule (v_registration_conflicts, migration 011), so Ops can cancel
// the extra one.

// RegistrationRefundRow is one cancelled registration as Ops sees it.
type RegistrationRefundRow struct {
	RegistrationID string     `json:"registrationId"`
	EventName      string     `json:"eventName"`
	EventStart     time.Time  `json:"eventStart"`
	FamilyName     string     `json:"familyName"`
	Phone          string     `json:"phone"`
	Total          float64    `json:"total"`
	CancelledAt    *time.Time `json:"cancelledAt,omitempty"`
	CancelledBy    string     `json:"cancelledBy"`
	CancelReason   string     `json:"cancelReason"`
	CancelNote     string     `json:"cancelNote,omitempty"`
	RefundStatus   string     `json:"refundStatus"`
	RefundAmount   float64    `json:"refundAmount"`
	RefundRef      string     `json:"refundRef,omitempty"`
	RefundNote     string     `json:"refundNote,omitempty"`
	RefundedBy     string     `json:"refundedBy,omitempty"`
	RefundedAt     *time.Time `json:"refundedAt,omitempty"`
	// The original charge, to reconcile against the gateway dashboard.
	Provider  string `json:"provider"`
	OrderRef  string `json:"orderRef"`
	PaymentID string `json:"paymentId"`
	// The policy decision: when it was paid, the terms stamped then, when and
	// how the request was originally made, on what basis, and why.
	PaidAt         *time.Time `json:"paidAt,omitempty"`
	RefundPolicy   string     `json:"refundPolicy,omitempty"`
	RequestedAt    *time.Time `json:"requestedAt,omitempty"`
	RequestChannel string     `json:"requestChannel,omitempty"`
	RefundBasis    string     `json:"refundBasis,omitempty"`
	RefundDecision string     `json:"refundDecision,omitempty"`
}

// RegistrationConflict is one person entered twice in one category.
type RegistrationConflict struct {
	EventName       string   `json:"eventName"`
	PersonName      string   `json:"personName"`
	CategoryName    string   `json:"categoryName"`
	Phone           string   `json:"phone"`
	RegistrationIDs []string `json:"registrationIds"`
	Statuses        []string `json:"statuses"`
	ActiveEntries   int      `json:"activeEntries"`
}

type registrationRefundService struct{ pool *pgxpool.Pool }

func (s registrationRefundService) list(ctx context.Context, status, q, onlyID string) ([]RegistrationRefundRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id::text, e.name, e.start_date, COALESCE(f.display_name,''), COALESCE(f.phone,''), r.total,
		       r.cancelled_at, r.cancelled_by, r.cancel_reason, r.cancel_note,
		       r.refund_status, r.refund_amount, r.refund_ref, r.refund_note, r.refunded_by, r.refunded_at,
		       COALESCE(p.provider,''), COALESCE(p.order_ref,''), COALESCE(p.payment_id,''),
		       r.paid_at, COALESCE(r.refund_policy,''), r.refund_requested_at, r.refund_request_channel,
		       r.refund_basis, r.refund_decision
		FROM registrations r
		JOIN events e ON e.id = r.event_id
		LEFT JOIN families f ON f.id = r.family_id
		LEFT JOIN LATERAL (SELECT provider, order_ref, payment_id FROM payments
		                   WHERE registration_id = r.id AND status = 'success'
		                   ORDER BY created_at LIMIT 1) p ON true
		WHERE r.refund_status <> 'not_applicable'
		  AND ($1 = '' OR r.refund_status = $1)
		  AND ($2 = '' OR f.phone = $2 OR p.order_ref = $2 OR p.payment_id = $2
		       OR r.id::text = lower($2) OR r.refund_ref = $2)
		  AND ($3 = '' OR r.id::text = $3)
		ORDER BY r.cancelled_at DESC NULLS LAST
		LIMIT 500`, status, q, onlyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RegistrationRefundRow{}
	for rows.Next() {
		var x RegistrationRefundRow
		if err := rows.Scan(&x.RegistrationID, &x.EventName, &x.EventStart, &x.FamilyName, &x.Phone, &x.Total,
			&x.CancelledAt, &x.CancelledBy, &x.CancelReason, &x.CancelNote,
			&x.RefundStatus, &x.RefundAmount, &x.RefundRef, &x.RefundNote, &x.RefundedBy, &x.RefundedAt,
			&x.Provider, &x.OrderRef, &x.PaymentID,
			&x.PaidAt, &x.RefundPolicy, &x.RequestedAt, &x.RequestChannel, &x.RefundBasis, &x.RefundDecision); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (s registrationRefundService) one(ctx context.Context, id string) (*RegistrationRefundRow, error) {
	list, err := s.list(ctx, "", "", id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, nil
	}
	return &list[0], nil
}

// cancelRegistration is the Ops cancellation of a paid registration on a
// support request (or organizer / statutory basis). Same locks, in the same
// order, as the family's cancel and every payment settle: event capacity
// lock, then the registration row. With preview it decides and writes
// nothing. A capture landing afterwards is filed for refund by the
// participant API (purchase closed), never honoured.
func (s registrationRefundService) cancelRegistration(ctx context.Context, id, actor string, req opsCancel, preview bool) (*opsOutcome, error) {
	if !isUUID(id) {
		return nil, httpx.ErrNotFound("registration not found")
	}
	var out opsOutcome
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var eventID string
		if err := tx.QueryRow(ctx, `SELECT event_id FROM registrations WHERE id=$1`, id).Scan(&eventID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.ErrNotFound("registration not found")
			}
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT stagex_lock_event_capacity($1)`, eventID); err != nil {
			return err
		}
		var f purchaseFacts
		if err := tx.QueryRow(ctx, `
			SELECT r.status, r.paid_at, COALESCE(r.refund_policy,''), COALESCE(r.refund_window_hours,0), now(),
			       (SELECT COALESCE(sum(amount),0) FROM payments WHERE registration_id=r.id AND status='success')
			FROM registrations r WHERE r.id=$1 FOR UPDATE`, id).
			Scan(&f.Status, &f.PaidAt, &f.Terms.Version, &f.Terms.WindowHours, &f.DBNow, &f.Captured); err != nil {
			return err
		}
		o, err := DecideOpsCancel("registration", f, req)
		if err != nil {
			return err
		}
		out = o
		if preview {
			return nil
		}
		if _, err := tx.Exec(ctx, `
			UPDATE registrations SET status='cancelled', cancelled_at=now(), cancelled_by=$2,
			       cancel_reason=$3, cancel_note=$4, refund_status=$5, refund_amount=$6,
			       refund_requested_at=$7, refund_request_channel=$8, refund_basis=$9, refund_decision=$10,
			       updated_at=now()
			WHERE id=$1`, id, actor, strings.TrimSpace(req.Reason), strings.TrimSpace(req.Note), o.RefundStatus, o.RefundAmount,
			o.RequestedAt, o.Channel, o.Basis, o.Decision); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE entries SET status='cancelled', updated_at=now() WHERE registration_id=$1 AND status='active'`, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// cancelBooking is the Ops cancellation of a confirmed seat booking, found by
// id or reference (SX-...). It releases the seats, locking their rows in
// seat order first (gotcha 11) so it cannot deadlock with a concurrent hold.
func (s registrationRefundService) cancelBooking(ctx context.Context, idOrRef, actor string, req opsCancel, preview bool) (*opsOutcome, error) {
	idOrRef = strings.TrimSpace(idOrRef)
	var out opsOutcome
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id, eventID string
		var f purchaseFacts
		err := tx.QueryRow(ctx, `
			SELECT b.id::text, b.event_id::text, b.status, b.confirmed_at,
			       COALESCE(b.refund_policy,''), COALESCE(b.refund_window_hours,0), now(),
			       (SELECT COALESCE(sum(amount),0) FROM booking_payments WHERE booking_id=b.id AND status='succeeded')
			FROM bookings b WHERE b.id::text = lower($1) OR b.reference = upper($1) FOR UPDATE OF b`, idOrRef).
			Scan(&id, &eventID, &f.Status, &f.PaidAt, &f.Terms.Version, &f.Terms.WindowHours, &f.DBNow, &f.Captured)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNotFound("booking not found")
		}
		if err != nil {
			return err
		}
		o, err := DecideOpsCancel("booking", f, req)
		if err != nil {
			return err
		}
		out = o
		if preview {
			return nil
		}
		// bookings.cancelled_by is a role (migration 008 CHECK: family, admin,
		// system), unlike registrations which store the actor; the admin who
		// recorded the request goes in the staff-only cancelled_by_admin (013).
		if _, err := tx.Exec(ctx, `
			UPDATE bookings SET status='cancelled', cancelled_at=now(), cancelled_by='admin', cancelled_by_admin=$10,
			       cancellation_reason=$2, cancellation_note=$3, refund_status=$4, refund_amount=$5,
			       refund_requested_at=$6, refund_request_channel=$7, refund_basis=$8, refund_decision=$9,
			       updated_at=now()
			WHERE id=$1`, id, strings.TrimSpace(req.Reason), strings.TrimSpace(req.Note), o.RefundStatus, o.RefundAmount,
			o.RequestedAt, o.Channel, o.Basis, o.Decision, actor); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE booking_items SET status='cancelled' WHERE booking_id=$1`, id); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT seat_id FROM event_seat_status WHERE event_id=$1 AND booking_id=$2
			ORDER BY seat_id FOR UPDATE`, eventID, id); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `
			UPDATE event_seat_status
			SET status='available', held_by=NULL, hold_group_id=NULL, hold_expires_at=NULL, booking_id=NULL, updated_at=now()
			WHERE event_id=$1 AND booking_id=$2`, eventID, id)
		return err
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

// recordRefund marks a registration refund completed (with its reference) or
// reopens it.
func (s registrationRefundService) recordRefund(ctx context.Context, id, actor string, u registrationRefundUpdate) (*RegistrationRefundRow, error) {
	if !isUUID(id) {
		return nil, httpx.ErrNotFound("registration not found")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var current string
		if err := tx.QueryRow(ctx, `SELECT refund_status FROM registrations WHERE id=$1 FOR UPDATE`, id).Scan(&current); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.ErrNotFound("registration not found")
			}
			return err
		}
		v, err := ValidateRegistrationRefund(current, u)
		if err != nil {
			return err
		}
		var at any
		by := ""
		if v.Status == RefundCompleted {
			at, by = time.Now(), actor
		}
		_, err = tx.Exec(ctx, `UPDATE registrations SET refund_status=$2, refund_ref=$3, refund_note=$4,
			refunded_by=$5, refunded_at=$6, updated_at=now() WHERE id=$1`, id, v.Status, v.RefundRef, v.Note, by, at)
		return err
	})
	if err != nil {
		return nil, err
	}
	row, err := s.one(ctx, id)
	if err == nil && row == nil {
		err = httpx.ErrNotFound("registration not found")
	}
	return row, err
}

func (s registrationRefundService) conflicts(ctx context.Context) ([]RegistrationConflict, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.name, p.name, c.name, COALESCE(f.phone,''),
		       v.registration_ids::text[], v.statuses::text[], v.active_entries
		FROM v_registration_conflicts v
		JOIN events e ON e.id = v.event_id
		JOIN people p ON p.id = v.person_id
		LEFT JOIN families f ON f.id = p.family_id
		JOIN event_categories ec ON ec.id = v.event_category_id
		JOIN admin_categories c ON c.id = ec.category_id
		ORDER BY e.name, p.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RegistrationConflict{}
	for rows.Next() {
		var x RegistrationConflict
		if err := rows.Scan(&x.EventName, &x.PersonName, &x.CategoryName, &x.Phone,
			&x.RegistrationIDs, &x.Statuses, &x.ActiveEntries); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func adminActor(r *http.Request) string {
	if id, ok := platauth.FromContext(r.Context()); ok && id.Email != "" {
		return id.Email
	}
	return "ops"
}

func registerRegistrationRefunds(mux *http.ServeMux, pool *pgxpool.Pool, guard func(http.Handler) http.Handler) {
	svc := registrationRefundService{pool}

	// The queue: ?status=pending_offline|completed&q=<phone|order|payment|registration id|refund ref>
	mux.Handle("GET /admin/ops/registration-refunds", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := svc.list(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("q"), "")
		respond(w, data, err)
	})))
	mux.Handle("PATCH /admin/ops/registration-refunds/{id}", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var u registrationRefundUpdate
		if err := httpx.Decode(r, &u); err != nil {
			httpx.Error(w, err)
			return
		}
		out, err := svc.recordRefund(r.Context(), r.PathValue("id"), adminActor(r), u)
		respond(w, out, err)
	})))
	// Support requests (policy §4): preview the decision, then cancel.
	// .../cancel/preview decides and writes nothing.
	for _, kind := range []string{"registrations", "bookings"} {
		kind := kind
		handle := func(preview bool) http.HandlerFunc {
			return func(w http.ResponseWriter, r *http.Request) {
				var req opsCancel
				if err := httpx.Decode(r, &req); err != nil {
					httpx.Error(w, err)
					return
				}
				var out *opsOutcome
				var err error
				if kind == "registrations" {
					out, err = svc.cancelRegistration(r.Context(), r.PathValue("id"), adminActor(r), req, preview)
				} else {
					out, err = svc.cancelBooking(r.Context(), r.PathValue("id"), adminActor(r), req, preview)
				}
				respond(w, out, err)
			}
		}
		mux.Handle("POST /admin/ops/"+kind+"/{id}/cancel", guard(handle(false)))
		mux.Handle("POST /admin/ops/"+kind+"/{id}/cancel/preview", guard(handle(true)))
	}
	mux.Handle("GET /admin/ops/registration-conflicts", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := svc.conflicts(r.Context())
		respond(w, data, err)
	})))
}
