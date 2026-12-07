// Package refundpolicy is the one implementation of the client's Cancellation
// & Refund Policy (version "iig-2026-12-07", see migration 013) for both
// paid registrations and seat bookings. It is pure: callers pass the database
// clock and the stamped terms, so tests pin every boundary exactly.
//
// This is the admin API's copy of Backend/internal/refundpolicy (separate Go
// module). The two must stay identical apart from this comment; each carries
// the same table test.
package refundpolicy

import (
	"fmt"
	"time"
)

// Bases a refund decision can rest on.
const (
	// A family asks to cancel (self-service or via support). Policy §2-§4:
	// full refund only if the request was SUBMITTED within the window.
	BasisCustomerRequest = "customer_request"
	// IIG StageX cancelled the event, programme, booking or service (§7):
	// full refund regardless of timing.
	BasisOrganizerCancellation = "organizer_cancellation"
	// A refund owed by law although the window has passed (§2, §3, §6, §8):
	// full refund, and Ops must record the legal ground.
	BasisStatutory = "statutory"
)

// Terms are what was stamped on the purchase at payment (§9). A zero value
// means the purchase was paid before any policy took effect.
type Terms struct {
	Version     string
	WindowHours int
}

// Known reports whether published terms applied at payment.
func (t Terms) Known() bool { return t.Version != "" && t.WindowHours > 0 }

// Deadline is the last instant a request may be submitted for a refund.
// "Within 48 hours" is inclusive: a request at exactly paidAt+48h qualifies.
func (t Terms) Deadline(paidAt time.Time) time.Time {
	return paidAt.Add(time.Duration(t.WindowHours) * time.Hour)
}

// Request is one cancellation request to decide.
type Request struct {
	Terms       Terms
	PaidAt      time.Time
	RequestedAt time.Time // when the family originally submitted it (§4)
	Basis       string
}

// Decision is the outcome: whether the captured amount is refunded, and the
// sentence Ops and the family both read.
type Decision struct {
	Refundable  bool      `json:"refundable"`
	Explanation string    `json:"explanation"`
	Deadline    time.Time `json:"deadline,omitempty"`
}

// ErrNeedsReview is returned for a customer request on a purchase paid before
// any published policy: there is no window to apply, so Ops must decide on
// another basis (organizer cancellation or statutory) or refuse explicitly.
type ErrNeedsReview struct{}

func (ErrNeedsReview) Error() string {
	return "this purchase was paid before the refund policy took effect; Ops must decide it on another basis"
}

// Decide applies the policy. It never looks at the event date and never at
// the review time: only payment time, submission time and the basis.
func Decide(r Request) (Decision, error) {
	switch r.Basis {
	case BasisOrganizerCancellation:
		return Decision{Refundable: true, Explanation: "Cancelled by IIG StageX: full refund (policy §7)."}, nil
	case BasisStatutory:
		return Decision{Refundable: true, Explanation: "Refund required by law despite the refund window (policy §2, §8)."}, nil
	case BasisCustomerRequest:
	default:
		return Decision{}, fmt.Errorf("unknown refund basis %q", r.Basis)
	}
	if !r.Terms.Known() {
		return Decision{}, ErrNeedsReview{}
	}
	if r.RequestedAt.Before(r.PaidAt) {
		return Decision{}, fmt.Errorf("the request cannot predate the payment")
	}
	deadline := r.Terms.Deadline(r.PaidAt)
	if r.RequestedAt.After(deadline) {
		return Decision{Refundable: false, Deadline: deadline, Explanation: fmt.Sprintf(
			"Requested %s after payment, outside the %d-hour refund window (policy %s §2-§3): no refund.",
			roundDuration(r.RequestedAt.Sub(r.PaidAt)), r.Terms.WindowHours, r.Terms.Version)}, nil
	}
	return Decision{Refundable: true, Deadline: deadline, Explanation: fmt.Sprintf(
		"Requested %s after payment, within the %d-hour refund window (policy %s §2): full refund, subject to transaction verification.",
		roundDuration(r.RequestedAt.Sub(r.PaidAt)), r.Terms.WindowHours, r.Terms.Version)}, nil
}

// SelfService reports whether the family may cancel by themselves at now.
// Families only cancel inside the window, always for a full refund; after it
// they contact support (§4), so nobody gives up a place by accident without
// a refund.
func SelfService(t Terms, paidAt, now time.Time) (ok bool, deadline time.Time, why string) {
	if !t.Known() {
		return false, time.Time{}, "this purchase predates the published refund policy; please contact support to cancel"
	}
	deadline = t.Deadline(paidAt)
	if now.After(deadline) {
		return false, deadline, fmt.Sprintf("the %d-hour refund window closed at %s; please contact support",
			t.WindowHours, deadline.In(ist).Format("2 Jan 2006, 3:04 PM IST"))
	}
	return true, deadline, ""
}

var ist = time.FixedZone("IST", 5*3600+1800)

func roundDuration(d time.Duration) string {
	h := int(d.Hours())
	m := int(d.Minutes()) % 60
	return fmt.Sprintf("%dh %02dm", h, m)
}
