package registrations

import (
	"strings"
	"time"

	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/refundpolicy"
)

// Registration cancellation: the rules, free of I/O (gap analysis #6).
//
// The refund rule is the client's Cancellation & Refund Policy, applied by
// package refundpolicy to registrations and seat bookings alike (it replaced
// the provisional event-day cut-off):
//
//   - only a PAID registration is cancelled (an unpaid draft is discarded);
//   - the whole registration is cancelled: no partial (per-participant)
//     cancellation is offered;
//   - a family may cancel by themselves only inside the refund window stamped
//     at payment (48 hours from successful payment), for a full refund of
//     everything captured; afterwards they contact support and Ops decides
//     on the request's original submission time (policy §4);
//   - refunds are made by hand through the original payment method and
//     recorded by Ops (refund_status pending_offline -> completed).

// CancellationReasons is the closed set a family or Ops may choose from, so
// "why do people cancel?" stays reportable. The note carries the detail.
var CancellationReasons = map[string]string{
	"change_of_plan":         "Change of plan",
	"unable_to_attend":       "Unable to attend",
	"health_or_travel":       "Health or travel issue",
	"duplicate_registration": "Registered twice by mistake",
	"other":                  "Other",
}

// CancelRequest is the body of a cancellation.
type CancelRequest struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
}

// CancelState is what cancellation is judged from: the status, and the
// payment time and refund terms stamped at payment (migration 013).
type CancelState struct {
	Status string
	PaidAt *time.Time
	Terms  refundpolicy.Terms
}

// Cancellation is the outcome reported back to the caller.
type Cancellation struct {
	RegistrationID string    `json:"registrationId"`
	Status         string    `json:"status"`
	CancelledAt    time.Time `json:"cancelledAt"`
	RefundStatus   string    `json:"refundStatus"`
	RefundAmount   float64   `json:"refundAmount"`
	Decision       string    `json:"decision"`
}

// CanCancel reports whether the family may cancel by themselves at now, the
// refund deadline (zero if none applies) and the reason they may not.
func CanCancel(st CancelState, now time.Time) (bool, time.Time, string) {
	switch st.Status {
	case "paid":
	case "cancelled":
		return false, time.Time{}, "this registration is already cancelled"
	case "pending", "held":
		return false, time.Time{}, "this registration is not paid yet; discard it instead"
	case "discarded":
		return false, time.Time{}, "this registration was discarded"
	default:
		return false, time.Time{}, "this registration cannot be cancelled"
	}
	if st.PaidAt == nil {
		return false, time.Time{}, "the payment time is not recorded; please contact support to cancel"
	}
	return refundpolicy.SelfService(st.Terms, *st.PaidAt, now)
}

// ValidateCancelRequest checks and normalises the reason and note.
func ValidateCancelRequest(req CancelRequest) (CancelRequest, error) {
	req.Reason = strings.TrimSpace(req.Reason)
	req.Note = strings.TrimSpace(req.Note)
	if req.Reason == "" {
		return req, httpx.ErrBadRequest("a cancellation reason is required")
	}
	if _, ok := CancellationReasons[req.Reason]; !ok {
		return req, httpx.ErrBadRequest("unknown cancellation reason: " + req.Reason)
	}
	if req.Reason == "other" && req.Note == "" {
		return req, httpx.ErrBadRequest(`please describe the reason when choosing "Other"`)
	}
	if len(req.Note) > 500 {
		return req, httpx.ErrBadRequest("the cancellation note is too long (max 500 characters)")
	}
	return req, nil
}

// RefundFor is the provisional refund rule: everything captured is owed back.
func RefundFor(captured float64) (status string, amount float64) {
	if captured <= 0 {
		return "not_applicable", 0
	}
	return "pending_offline", round2(captured)
}
