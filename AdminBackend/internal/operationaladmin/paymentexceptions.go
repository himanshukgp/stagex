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

// Payment exceptions — Operational Admin.
//
// The participant API files one row in payment_exceptions whenever money is
// captured but the purchase cannot be fulfilled. This screen is where Ops finds
// it (by family phone, booking reference, Razorpay order or payment id),
// refunds it in the Razorpay Dashboard and records the refund reference.
//
// A late-capture seat booking ALSO carries refund_status on the booking itself
// (the Ticket Sales queue). The two are kept in step in one transaction from
// either side, so a refund is never recorded twice or left half-closed.

// PaymentExceptionRow is one exception as Ops sees it.
type PaymentExceptionRow struct {
	ID             string     `json:"id"`
	PurchaseKind   string     `json:"purchaseKind"`
	PurchaseID     string     `json:"purchaseId"`
	PurchaseRef    string     `json:"purchaseRef"` // booking reference, or registration id
	EventName      string     `json:"eventName"`
	FamilyName     string     `json:"familyName"`
	Phone          string     `json:"phone"`
	OrderRef       string     `json:"orderRef"`
	PaymentID      string     `json:"paymentId"`
	Amount         float64    `json:"amount"`
	Reason         string     `json:"reason"`
	Status         string     `json:"status"`
	RefundRef      string     `json:"refundRef,omitempty"`
	ResolutionNote string     `json:"resolutionNote,omitempty"`
	ResolvedBy     string     `json:"resolvedBy,omitempty"`
	ResolvedAt     *time.Time `json:"resolvedAt,omitempty"`
	CreatedAt      time.Time  `json:"createdAt"`
}

type exceptionService struct{ pool *pgxpool.Pool }

// list returns exceptions newest first. q matches any reference Ops might be
// holding: family phone, booking reference, purchase id, order or payment id.
func (s exceptionService) list(ctx context.Context, status, q string) ([]PaymentExceptionRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT x.id, x.purchase_kind, x.purchase_id::text,
		       COALESCE(b.reference, x.purchase_id::text),
		       COALESCE(eb.name, er.name, ''),
		       COALESCE(f.display_name, ''), COALESCE(f.phone, ''),
		       x.order_ref, x.payment_id, x.amount, x.reason, x.status,
		       x.refund_ref, x.resolution_note, x.resolved_by, x.resolved_at, x.created_at
		FROM payment_exceptions x
		LEFT JOIN families f ON f.id = x.family_id
		LEFT JOIN bookings b ON x.purchase_kind = 'booking' AND b.id = x.purchase_id
		LEFT JOIN events eb ON eb.id = b.event_id
		LEFT JOIN registrations r ON x.purchase_kind = 'registration' AND r.id = x.purchase_id
		LEFT JOIN events er ON er.id = r.event_id
		WHERE ($1 = '' OR x.status = $1)
		  AND ($2 = '' OR f.phone = $2 OR x.order_ref = $2 OR x.payment_id = $2
		       OR b.reference = upper($2) OR x.purchase_id::text = lower($2))
		ORDER BY x.created_at DESC
		LIMIT 500`, status, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PaymentExceptionRow{}
	for rows.Next() {
		var x PaymentExceptionRow
		if err := rows.Scan(&x.ID, &x.PurchaseKind, &x.PurchaseID, &x.PurchaseRef, &x.EventName,
			&x.FamilyName, &x.Phone, &x.OrderRef, &x.PaymentID, &x.Amount, &x.Reason, &x.Status,
			&x.RefundRef, &x.ResolutionNote, &x.ResolvedBy, &x.ResolvedAt, &x.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

// resolve records Ops' decision, keeping a linked booking refund in step.
func (s exceptionService) resolve(ctx context.Context, id, actor string, u exceptionUpdate) (*PaymentExceptionRow, error) {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var current, kind, purchaseID string
		if err := tx.QueryRow(ctx, `SELECT status, purchase_kind, purchase_id::text
			FROM payment_exceptions WHERE id=$1 FOR UPDATE`, id).Scan(&current, &kind, &purchaseID); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.ErrNotFound("payment exception not found")
			}
			return err
		}
		v, err := ValidateExceptionUpdate(current, u)
		if err != nil {
			return err
		}
		var resolvedAt any
		resolvedBy := ""
		if v.Status != ExceptionRefundDue {
			resolvedAt, resolvedBy = time.Now(), actor
		}
		if _, err = tx.Exec(ctx, `UPDATE payment_exceptions
			SET status=$2, refund_ref=$3, resolution_note=$4, resolved_by=$5, resolved_at=$6, updated_at=now()
			WHERE id=$1`, id, v.Status, v.RefundRef, v.Note, resolvedBy, resolvedAt); err != nil {
			return err
		}
		if kind != "booking" {
			return nil
		}
		// The same money on the Ticket Sales queue (only late-capture bookings
		// carry a booking-level refund; for the others this matches nothing).
		bookingRefund, bookingNote := "pending_offline", ""
		var refundedAt any
		if v.Status == ExceptionRefunded {
			bookingRefund, bookingNote, refundedAt = "completed", "Razorpay refund "+v.RefundRef, time.Now()
		}
		if v.Status == ExceptionResolved {
			return nil // closing without a refund leaves the booking's own queue to Ops
		}
		_, err = tx.Exec(ctx, `UPDATE bookings SET refund_status=$2, refund_note=$3, refunded_at=$4, updated_at=now()
			WHERE id=$1 AND status='cancelled' AND refund_status IN ('pending_offline','completed')`,
			purchaseID, bookingRefund, bookingNote, refundedAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	list, err := s.list(ctx, "", "")
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].ID == id {
			return &list[i], nil
		}
	}
	return nil, httpx.ErrNotFound("payment exception not found")
}

func registerPaymentExceptions(mux *http.ServeMux, pool *pgxpool.Pool, guard func(http.Handler) http.Handler) {
	svc := exceptionService{pool}

	// The queue: ?status=refund_due|refunded|resolved&q=<phone|ref|order|payment>
	mux.Handle("GET /admin/ops/payment-exceptions", guard(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			data, err := svc.list(r.Context(), r.URL.Query().Get("status"), r.URL.Query().Get("q"))
			respond(w, data, err)
		})))

	// Record a refund (with its Razorpay refund id), close without one, or reopen.
	mux.Handle("PATCH /admin/ops/payment-exceptions/{id}", guard(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			var u exceptionUpdate
			if err := httpx.Decode(r, &u); err != nil {
				httpx.Error(w, err)
				return
			}
			actor := "ops"
			if id, ok := platauth.FromContext(r.Context()); ok && id.Email != "" {
				actor = id.Email
			}
			out, err := svc.resolve(r.Context(), r.PathValue("id"), actor, u)
			respond(w, out, err)
		})))
}
