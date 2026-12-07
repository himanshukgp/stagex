package operationaladmin

import (
	"errors"
	"testing"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

func TestValidateExceptionUpdate(t *testing.T) {
	ok := []struct {
		current string
		u       exceptionUpdate
	}{
		{ExceptionRefundDue, exceptionUpdate{Status: ExceptionRefunded, RefundRef: " rfnd_1 "}},
		{ExceptionRefundDue, exceptionUpdate{Status: ExceptionResolved, Note: "duplicate test payment, merchant voided"}},
		{ExceptionRefunded, exceptionUpdate{Status: ExceptionRefundDue}},
		{ExceptionResolved, exceptionUpdate{Status: ExceptionRefundDue}},
	}
	for _, c := range ok {
		got, err := ValidateExceptionUpdate(c.current, c.u)
		if err != nil {
			t.Fatalf("%s -> %+v rejected: %v", c.current, c.u, err)
		}
		if c.u.Status == ExceptionRefunded && got.RefundRef != "rfnd_1" {
			t.Fatalf("refund ref not trimmed: %q", got.RefundRef)
		}
	}

	bad := []struct {
		current string
		u       exceptionUpdate
		status  int
	}{
		{ExceptionRefundDue, exceptionUpdate{Status: ExceptionRefunded}, 400},            // no refund ref
		{ExceptionRefundDue, exceptionUpdate{Status: ExceptionResolved, Note: " "}, 400}, // no reason
		{ExceptionRefundDue, exceptionUpdate{Status: "paid"}, 400},
		{ExceptionRefundDue, exceptionUpdate{Status: ExceptionRefundDue}, 409},
		{ExceptionRefunded, exceptionUpdate{Status: ExceptionResolved, Note: "x"}, 409}, // must reopen first
		{ExceptionResolved, exceptionUpdate{Status: ExceptionRefunded, RefundRef: "r"}, 409},
	}
	for _, c := range bad {
		_, err := ValidateExceptionUpdate(c.current, c.u)
		var apiErr *httpx.APIError
		if !errors.As(err, &apiErr) || apiErr.Status != c.status {
			t.Fatalf("%s -> %+v: got %v, want HTTP %d", c.current, c.u, err, c.status)
		}
	}
}
