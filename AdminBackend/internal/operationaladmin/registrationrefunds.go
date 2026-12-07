package operationaladmin

import (
	"context"
	"errors"
	"net/http"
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
		       COALESCE(p.provider,''), COALESCE(p.order_ref,''), COALESCE(p.payment_id,'')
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
			&x.Provider, &x.OrderRef, &x.PaymentID); err != nil {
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

// cancel is the Ops cancellation. Same locks, in the same order, as the
// family's cancel and every payment settle: event capacity lock, then the
// registration row. A capture landing afterwards is filed for refund by the
// participant API (purchase closed), never honoured.
func (s registrationRefundService) cancel(ctx context.Context, id, actor string, req registrationCancel) (map[string]any, error) {
	if !isUUID(id) {
		return nil, httpx.ErrNotFound("registration not found")
	}
	out := map[string]any{"registrationId": id}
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
		var status string
		if err := tx.QueryRow(ctx, `SELECT status FROM registrations WHERE id=$1 FOR UPDATE`, id).Scan(&status); err != nil {
			return err
		}
		v, err := ValidateRegistrationCancel(status, req)
		if err != nil {
			return err
		}
		var captured float64
		if err := tx.QueryRow(ctx, `SELECT COALESCE(sum(amount),0) FROM payments WHERE registration_id=$1 AND status='success'`, id).
			Scan(&captured); err != nil {
			return err
		}
		refund := RefundNotApplicable
		if captured > 0 {
			refund = RefundPending
		}
		if _, err := tx.Exec(ctx, `
			UPDATE registrations SET status='cancelled', cancelled_at=now(), cancelled_by=$2,
			       cancel_reason=$3, cancel_note=$4, refund_status=$5, refund_amount=$6, updated_at=now()
			WHERE id=$1`, id, actor, v.Reason, v.Note, refund, captured); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE entries SET status='cancelled', updated_at=now() WHERE registration_id=$1 AND status='active'`, id); err != nil {
			return err
		}
		out["status"], out["refundStatus"], out["refundAmount"] = "cancelled", refund, captured
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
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
	mux.Handle("POST /admin/ops/registrations/{id}/cancel", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req registrationCancel
		if err := httpx.Decode(r, &req); err != nil {
			httpx.Error(w, err)
			return
		}
		out, err := svc.cancel(r.Context(), r.PathValue("id"), adminActor(r), req)
		respond(w, out, err)
	})))
	mux.Handle("GET /admin/ops/registration-conflicts", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := svc.conflicts(r.Context())
		respond(w, data, err)
	})))
}
