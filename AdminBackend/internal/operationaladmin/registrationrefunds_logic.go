package operationaladmin

import (
	"errors"
	"math"
	"strings"
	"time"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
	"github.com/iig/stagex/adminbackend/internal/platform/refundpolicy"
)

// Cancellation and refunds: Ops rules, free of I/O.
//
// The refund rule is the client's Cancellation & Refund Policy
// (platform/refundpolicy, identical to the participant API's copy): 48 hours
// from successful payment, judged on when the family ORIGINALLY submitted the
// request (§4), never on when Ops reviews it. Ops handles the requests that
// reach support (email, phone): it records the original submission time and
// channel, previews the decision, then cancels. Bases other than a customer
// request: organizer cancellation (§7) and statutory obligation (§2, §6, §8)
// both refund in full. Failed or duplicate payments are not handled here;
// they are payment exceptions, outside the 48-hour rule (§6).
//
// Reason sets MUST match Backend/internal/registrations/cancel.go and
// Backend/internal/tickets/logic.go.

// RegistrationCancellationReasons mirrors registrations.CancellationReasons.
var RegistrationCancellationReasons = map[string]bool{
	"change_of_plan": true, "unable_to_attend": true, "health_or_travel": true,
	"duplicate_registration": true, "other": true,
}

// BookingCancellationReasons mirrors tickets.CancellationReasons.
var BookingCancellationReasons = map[string]bool{
	"change_of_plan": true, "unable_to_attend": true, "wrong_seats": true,
	"duplicate_booking": true, "travel_issue": true, "other": true,
}

// SupportChannels are how a request reaches Ops (policy §4: contact the
// support team). Self-service cancellations never come through Ops.
var SupportChannels = map[string]bool{"email": true, "phone": true, "other": true}

// opsCancel is the body of an Ops cancellation (and of its preview).
type opsCancel struct {
	Reason string `json:"reason"`
	Note   string `json:"note"`
	// Basis: customer_request | organizer_cancellation | statutory.
	Basis string `json:"basis"`
	// Channel and RequestedAt describe the family's ORIGINAL request; both are
	// required for a customer request. RFC 3339 (the UI sends IST).
	Channel     string `json:"channel"`
	RequestedAt string `json:"requestedAt"`
}

// purchaseFacts is what the decision needs from the purchase row.
type purchaseFacts struct {
	Status   string // registration: paid; booking: confirmed
	PaidAt   *time.Time
	Terms    refundpolicy.Terms
	Captured float64
	DBNow    time.Time
}

// opsOutcome is the preview and the record written on cancel.
type opsOutcome struct {
	Basis        string     `json:"basis"`
	RequestedAt  time.Time  `json:"requestedAt"`
	Channel      string     `json:"channel"`
	Refundable   bool       `json:"refundable"`
	RefundStatus string     `json:"refundStatus"`
	RefundAmount float64    `json:"refundAmount"`
	Decision     string     `json:"decision"`
	Policy       string     `json:"policy,omitempty"`
	Deadline     *time.Time `json:"deadline,omitempty"`
}

// DecideOpsCancel validates an Ops cancellation of a registration
// (kind "registration") or booking ("booking") and decides its refund.
func DecideOpsCancel(kind string, f purchaseFacts, req opsCancel) (opsOutcome, error) {
	req.Reason, req.Note = strings.TrimSpace(req.Reason), strings.TrimSpace(req.Note)
	reasons, paidStatus := RegistrationCancellationReasons, "paid"
	if kind == "booking" {
		reasons, paidStatus = BookingCancellationReasons, "confirmed"
	}
	if !reasons[req.Reason] {
		return opsOutcome{}, httpx.ErrBadRequest("a known cancellation reason is required")
	}
	if req.Reason == "other" && req.Note == "" {
		return opsOutcome{}, httpx.ErrBadRequest(`describe the reason when choosing "other"`)
	}
	if len(req.Note) > 500 {
		return opsOutcome{}, httpx.ErrBadRequest("note is too long")
	}
	if f.Status != paidStatus {
		if f.Status == "cancelled" {
			return opsOutcome{}, httpx.NewError(409, "cannot_cancel", "this "+kind+" is already cancelled")
		}
		return opsOutcome{}, httpx.NewError(409, "cannot_cancel", "only a paid "+kind+" can be cancelled; unpaid ones expire on their own")
	}
	if f.PaidAt == nil {
		return opsOutcome{}, httpx.NewError(409, "cannot_cancel", "the payment time is not recorded for this "+kind)
	}
	out := opsOutcome{Basis: req.Basis, Channel: req.Channel, RequestedAt: f.DBNow, Policy: f.Terms.Version}
	switch req.Basis {
	case refundpolicy.BasisCustomerRequest:
		if !SupportChannels[req.Channel] {
			return opsOutcome{}, httpx.ErrBadRequest("say how the request reached support: email, phone or other")
		}
		at, err := time.Parse(time.RFC3339, strings.TrimSpace(req.RequestedAt))
		if err != nil {
			return opsOutcome{}, httpx.ErrBadRequest("requestedAt (when the family originally asked) is required, RFC 3339")
		}
		if at.After(f.DBNow) {
			return opsOutcome{}, httpx.ErrBadRequest("requestedAt cannot be in the future")
		}
		out.RequestedAt = at
	case refundpolicy.BasisOrganizerCancellation:
		out.Channel = "organizer"
	case refundpolicy.BasisStatutory:
		if req.Note == "" {
			return opsOutcome{}, httpx.ErrBadRequest("record the legal ground in the note for a statutory refund")
		}
		out.Channel = "statutory"
	default:
		return opsOutcome{}, httpx.ErrBadRequest("basis must be customer_request, organizer_cancellation or statutory")
	}
	d, err := refundpolicy.Decide(refundpolicy.Request{Terms: f.Terms, PaidAt: *f.PaidAt, RequestedAt: out.RequestedAt, Basis: req.Basis})
	if errors.As(err, &refundpolicy.ErrNeedsReview{}) {
		return opsOutcome{}, httpx.NewError(409, "policy_review", err.Error()+
			" (organizer_cancellation, or statutory with the legal ground)")
	}
	if err != nil {
		return opsOutcome{}, httpx.ErrBadRequest(err.Error())
	}
	out.Refundable, out.Decision = d.Refundable, d.Explanation
	if !d.Deadline.IsZero() {
		out.Deadline = &d.Deadline
	}
	if d.Refundable && f.Captured > 0 {
		out.RefundStatus, out.RefundAmount = RefundPending, math.Round(f.Captured*100)/100
	} else {
		out.RefundStatus = RefundNotApplicable
		if d.Refundable {
			out.Decision += " No payment was captured, so nothing is owed."
		}
	}
	return out, nil
}

// Refund statuses on registrations (migration 012), the bookings vocabulary.
const (
	RefundNotApplicable = "not_applicable"
	RefundPending       = "pending_offline"
	RefundCompleted     = "completed"
)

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
