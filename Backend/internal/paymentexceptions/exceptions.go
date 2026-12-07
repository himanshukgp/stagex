// Package paymentexceptions files captured payments that StageX cannot fulfil.
//
// Both checkouts (registration fees in `payments`, seat bookings in `tickets`)
// can receive money they cannot honour: a second payment captured against an
// already-paid order, a capture that lands after the purchase was cancelled,
// or a late capture after the seats were resold. The gateway keeps that money,
// so it must become a refund that Ops can find by purchase, order or payment
// reference. This package is the one place that writes such a record.
//
// File runs inside the caller's transaction, next to the decision that the
// purchase cannot be fulfilled, so the two commit or roll back together.
package paymentexceptions

import (
	"context"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/iig/stagex/backend/internal/platform/httpx"
)

// Purchase kinds, matching the CHECK constraint in 010_payment_exceptions.sql.
const (
	KindRegistration = "registration"
	KindBooking      = "booking"
)

// Reasons are stored verbatim and shown to Ops, so they are written for people.
const (
	ReasonAlreadyPaid     = "a different payment already settled this purchase"
	ReasonPurchaseClosed  = "the purchase was no longer open when the payment was captured"
	ReasonTotalChanged    = "the purchase total changed after the payment order was created"
	ReasonSeatsReleased   = "the seats were released before the payment completed"
	ReasonOrderSuperseded = "the payment order was no longer open when the payment was captured"
	ReasonDraftExpired    = "the registration expired and its place was taken before the payment was captured"
)

// Exception is one captured payment that could not be fulfilled.
type Exception struct {
	Kind       string
	PurchaseID string
	FamilyID   string
	OrderRef   string
	PaymentID  string
	Amount     float64
	Reason     string
}

// Execer is satisfied by pgx.Tx and *pgxpool.Pool.
type Execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

// File records e once. A repeat for the same payment ID is a no-op, so
// redelivered webhooks and replayed callbacks cannot double-count a refund.
func File(ctx context.Context, db Execer, e Exception) error {
	_, err := db.Exec(ctx, `
		INSERT INTO payment_exceptions
		  (purchase_kind, purchase_id, family_id, provider, order_ref, payment_id, amount, reason)
		VALUES ($1, $2, $3, 'razorpay', $4, $5, $6, $7)
		ON CONFLICT (payment_id) DO NOTHING`,
		e.Kind, e.PurchaseID, e.FamilyID, e.OrderRef, e.PaymentID, e.Amount, e.Reason)
	return err
}

// ErrRefundDue is what the buyer's own callback receives when their payment was
// captured but filed as an exception. It is a 4xx, so the webhook handler
// acknowledges the event instead of asking Razorpay to redeliver it.
func ErrRefundDue() *httpx.APIError {
	return httpx.NewError(409, "refund_due",
		"We received this payment but could not complete the purchase. "+
			"It has been recorded for a refund, and our team will contact you.")
}
