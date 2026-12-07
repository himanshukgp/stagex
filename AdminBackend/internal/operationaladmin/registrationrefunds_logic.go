package operationaladmin

import (
	"strings"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// Registration cancellation and refunds: Ops rules, free of I/O.
//
// The participant API's registrations package owns the policy (provisional,
// pending the merchant's written refund policy): only a paid registration is
// cancelled, everything captured is owed back, refunds are made by hand. Ops
// may cancel after the family's cut-off. These constants MUST match
// Backend/internal/registrations/cancel.go and migration 012.

// RegistrationCancellationReasons mirrors registrations.CancellationReasons.
var RegistrationCancellationReasons = map[string]bool{
	"change_of_plan": true, "unable_to_attend": true, "health_or_travel": true,
	"duplicate_registration": true, "other": true,
}

// Refund statuses on registrations (migration 012), the bookings vocabulary.
const (
	RefundNotApplicable = "not_applicable"
	RefundPending       = "pending_offline"
	RefundCompleted     = "completed"
)

type registrationCancel struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
}

// ValidateRegistrationCancel checks an Ops cancellation request and the
// registration's current status.
func ValidateRegistrationCancel(status string, req registrationCancel) (registrationCancel, error) {
	req.Reason, req.Note = strings.TrimSpace(req.Reason), strings.TrimSpace(req.Note)
	if !RegistrationCancellationReasons[req.Reason] {
		return req, httpx.ErrBadRequest("a known cancellation reason is required")
	}
	if req.Reason == "other" && req.Note == "" {
		return req, httpx.ErrBadRequest(`describe the reason when choosing "other"`)
	}
	if len(req.Note) > 500 {
		return req, httpx.ErrBadRequest("note is too long")
	}
	switch status {
	case "paid":
		return req, nil
	case "cancelled":
		return req, httpx.NewError(409, "cannot_cancel", "this registration is already cancelled")
	default:
		return req, httpx.NewError(409, "cannot_cancel", "only a paid registration can be cancelled; unpaid drafts expire on their own")
	}
}

// registrationRefundUpdate is the PATCH body for the refund queue.
type registrationRefundUpdate struct {
	Status    string `json:"status"`    // completed | pending_offline (reopen)
	RefundRef string `json:"refundRef"` // gateway refund id or offline receipt; required for completed
	Note      string `json:"note"`
}

// ValidateRegistrationRefund checks a refund record before it is written.
// Completion needs the reference Ops reconciles against (Razorpay refund id or
// an offline receipt number). A completed refund can be reopened, never
// silently rewritten; a registration that owes nothing has no refund to record.
func ValidateRegistrationRefund(current string, u registrationRefundUpdate) (registrationRefundUpdate, error) {
	u.RefundRef, u.Note = strings.TrimSpace(u.RefundRef), strings.TrimSpace(u.Note)
	if current == RefundNotApplicable {
		return u, httpx.NewError(409, "no_refund_due", "this registration owes no refund")
	}
	if len(u.Note) > 500 || len(u.RefundRef) > 64 {
		return u, httpx.ErrBadRequest("refundRef or note is too long")
	}
	switch u.Status {
	case RefundCompleted:
		if u.RefundRef == "" {
			return u, httpx.ErrBadRequest("refundRef is required to mark a refund completed")
		}
		if current == RefundCompleted {
			return u, httpx.ErrConflict("this refund is already recorded; reopen it first")
		}
	case RefundPending:
		if current == RefundPending {
			return u, httpx.ErrConflict("this refund is already pending")
		}
		u.RefundRef = ""
	default:
		return u, httpx.ErrBadRequest(`status must be "completed" or "pending_offline"`)
	}
	return u, nil
}
