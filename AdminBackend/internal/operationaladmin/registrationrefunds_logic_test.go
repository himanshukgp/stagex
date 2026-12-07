package operationaladmin

import (
	"errors"
	"testing"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

func apiCode(err error) string {
	var e *httpx.APIError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestValidateRegistrationCancel(t *testing.T) {
	cases := []struct {
		status string
		req    registrationCancel
		code   string
	}{
		{"paid", registrationCancel{Reason: "unable_to_attend"}, ""},
		{"paid", registrationCancel{Reason: "other", Note: "venue change"}, ""},
		{"paid", registrationCancel{Reason: "other"}, "bad_request"},
		{"paid", registrationCancel{Reason: "wrong_seats"}, "bad_request"},
		{"cancelled", registrationCancel{Reason: "change_of_plan"}, "cannot_cancel"},
		{"pending", registrationCancel{Reason: "change_of_plan"}, "cannot_cancel"},
	}
	for _, c := range cases {
		if _, err := ValidateRegistrationCancel(c.status, c.req); apiCode(err) != c.code {
			t.Errorf("%s %+v: got %q want %q", c.status, c.req, apiCode(err), c.code)
		}
	}
}

func TestValidateRegistrationRefund(t *testing.T) {
	cases := []struct {
		current string
		u       registrationRefundUpdate
		code    string
	}{
		{RefundPending, registrationRefundUpdate{Status: RefundCompleted, RefundRef: "rfnd_1"}, ""},
		{RefundPending, registrationRefundUpdate{Status: RefundCompleted}, "bad_request"},
		{RefundCompleted, registrationRefundUpdate{Status: RefundCompleted, RefundRef: "rfnd_2"}, "conflict"},
		{RefundCompleted, registrationRefundUpdate{Status: RefundPending, Note: "wrong id"}, ""},
		{RefundPending, registrationRefundUpdate{Status: RefundPending}, "conflict"},
		{RefundNotApplicable, registrationRefundUpdate{Status: RefundCompleted, RefundRef: "x"}, "no_refund_due"},
		{RefundPending, registrationRefundUpdate{Status: "refunded", RefundRef: "x"}, "bad_request"},
	}
	for _, c := range cases {
		if _, err := ValidateRegistrationRefund(c.current, c.u); apiCode(err) != c.code {
			t.Errorf("%s %+v: got %q want %q", c.current, c.u, apiCode(err), c.code)
		}
	}
}
