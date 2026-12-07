// Package finance holds the one rule every admin deletion path shares: never
// erase a money record (gap analysis #6, checkpoint 3 slice 6).
//
// Event deletion used to cascade through entries, payments and registrations,
// and Ops participant removal deleted entries outright, so a paid order, its
// gateway references and any refund owed could vanish. Payments are the trail
// Ops reconciles the Razorpay Dashboard against; they must outlive any admin
// action. Deleting is still allowed for events that never took money.
package finance

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// Queryer is satisfied by *pgxpool.Pool and pgx.Tx.
type Queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// EventHistory counts the records that make an event financial history:
// any payment order opened for its registrations (even unpaid: an open
// gateway order can still capture), any paid or cancelled registration, and
// any ticket booking.
func EventHistory(ctx context.Context, q Queryer, eventID string) (orders, registrations, bookings int, err error) {
	err = q.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM payments p JOIN registrations r ON r.id = p.registration_id WHERE r.event_id = $1),
		       (SELECT count(*) FROM registrations WHERE event_id = $1 AND status IN ('paid','cancelled')),
		       (SELECT count(*) FROM bookings WHERE event_id = $1)`, eventID).
		Scan(&orders, &registrations, &bookings)
	return
}

// GuardEventDeletion refuses (409 event_has_history) to delete an event that
// holds any money record.
func GuardEventDeletion(ctx context.Context, q Queryer, eventID string) error {
	orders, regs, bookings, err := EventHistory(ctx, q, eventID)
	if err != nil {
		return err
	}
	if orders+regs+bookings > 0 {
		return httpx.NewError(http.StatusConflict, "event_has_history", fmt.Sprintf(
			"this event has %d payment order(s), %d paid or cancelled registration(s) and %d ticket booking(s); "+
				"they are financial records and cannot be deleted. Unpublish the event instead, and cancel registrations so refunds are tracked",
			orders, regs, bookings))
	}
	return nil
}
