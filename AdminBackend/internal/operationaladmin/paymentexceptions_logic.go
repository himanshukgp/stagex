package operationaladmin

import (
	"strings"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// Payment exceptions — the rules, kept free of I/O so they are unit-tested.
//
// An exception is captured money the participant API could not turn into a
// registration or booking (see Backend/internal/paymentexceptions). Ops works
// the queue here: refund it in the Razorpay Dashboard and record the refund
// reference, or close it without a refund and say why.

// Exception statuses, matching the CHECK constraint in
// Backend/.../migrations/010_payment_exceptions.sql.
const (
	ExceptionRefundDue = "refund_due"
	ExceptionRefunded  = "refunded"
	ExceptionResolved  = "resolved"
)

// exceptionUpdate is the PATCH body.
type exceptionUpdate struct {
	Status    string `json:"status"`    // refund_due | refunded | resolved
	RefundRef string `json:"refundRef"` // gateway refund id, required for refunded
	Note      string `json:"note"`      // required for resolved
}

// ValidateExceptionUpdate checks a resolution before it is written.
//
//   - refunded needs the gateway refund reference, so the Dashboard and StageX
//     can be reconciled line by line;
//   - resolved (closed with no refund) needs a note saying why;
//   - refund_due reopens a mistaken resolution;
//   - a closed exception may only be reopened, never silently re-closed with
//     different details.
func ValidateExceptionUpdate(current string, u exceptionUpdate) (exceptionUpdate, error) {
	u.RefundRef = strings.TrimSpace(u.RefundRef)
	u.Note = strings.TrimSpace(u.Note)
	switch u.Status {
	case ExceptionRefunded:
		if u.RefundRef == "" {
			return u, httpx.ErrBadRequest("refundRef is required to mark a payment refunded")
		}
		if len(u.RefundRef) > 64 {
			return u, httpx.ErrBadRequest("refundRef is too long")
		}
	case ExceptionResolved:
		if u.Note == "" {
			return u, httpx.ErrBadRequest("note is required to close an exception without a refund")
		}
		u.RefundRef = ""
	case ExceptionRefundDue:
		u.RefundRef = ""
	default:
		return u, httpx.ErrBadRequest(`status must be "refund_due", "refunded" or "resolved"`)
	}
	if len(u.Note) > 500 {
		return u, httpx.ErrBadRequest("note is too long")
	}
	if current != ExceptionRefundDue && u.Status != ExceptionRefundDue {
		return u, httpx.ErrConflict("this exception is already closed; reopen it first")
	}
	if current == ExceptionRefundDue && u.Status == ExceptionRefundDue {
		return u, httpx.ErrConflict("this exception is already open")
	}
	return u, nil
}
