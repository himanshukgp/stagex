package operationaladmin

import (
	"errors"
	"testing"
	"time"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
	"github.com/iig/stagex/adminbackend/internal/platform/refundpolicy"
)

func apiCode(err error) string {
	var e *httpx.APIError
	if errors.As(err, &e) {
		return e.Code
	}
	return ""
}

func TestDecideOpsCancel(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	paid := time.Date(2027, 1, 10, 18, 30, 0, 0, ist)
	reviewed := paid.Add(96 * time.Hour) // Ops looks at the queue four days later
	terms := refundpolicy.Terms{Version: "iig-2026-12-07", WindowHours: 48}
	reg := purchaseFacts{Status: "paid", PaidAt: &paid, Terms: terms, Captured: 3, DBNow: reviewed}
	at := func(d time.Duration) string { return paid.Add(d).Format(time.RFC3339) }
	email := func(d time.Duration) opsCancel {
		return opsCancel{Reason: "unable_to_attend", Basis: "customer_request", Channel: "email", RequestedAt: at(d)}
	}
	cases := []struct {
		name       string
		kind       string
		facts      purchaseFacts
		req        opsCancel
		code       string
		refundable bool
		status     string
	}{
		{"emailed at exactly 48h, reviewed at 96h", "registration", reg, email(48 * time.Hour), "", true, RefundPending},
		{"emailed at 47h59m, reviewed at 96h", "registration", reg, email(47*time.Hour + 59*time.Minute), "", true, RefundPending},
		{"emailed at 48h + 1s", "registration", reg, email(48*time.Hour + time.Second), "", false, RefundNotApplicable},
		{"organizer cancels on day 4", "registration", reg, opsCancel{Reason: "other", Note: "event cancelled", Basis: "organizer_cancellation"}, "", true, RefundPending},
		{"statutory needs the legal ground", "registration", reg, opsCancel{Reason: "change_of_plan", Basis: "statutory"}, "bad_request", false, ""},
		{"statutory with ground", "registration", reg, opsCancel{Reason: "change_of_plan", Basis: "statutory", Note: "unauthorised transaction"}, "", true, RefundPending},
		{"customer request needs a channel", "registration", reg, opsCancel{Reason: "change_of_plan", Basis: "customer_request", RequestedAt: at(time.Hour)}, "bad_request", false, ""},
		{"customer request needs the original time", "registration", reg, opsCancel{Reason: "change_of_plan", Basis: "customer_request", Channel: "phone"}, "bad_request", false, ""},
		{"request in the future", "registration", reg, email(200 * time.Hour), "bad_request", false, ""},
		{"request before payment", "registration", reg, email(-time.Hour), "bad_request", false, ""},
		{"legacy purchase, customer request", "registration", purchaseFacts{Status: "paid", PaidAt: &paid, Captured: 3, DBNow: reviewed}, email(time.Hour), "policy_review", false, ""},
		{"booking reasons differ", "booking", purchaseFacts{Status: "confirmed", PaidAt: &paid, Terms: terms, Captured: 2, DBNow: reviewed}, opsCancel{Reason: "wrong_seats", Basis: "customer_request", Channel: "phone", RequestedAt: at(10 * time.Hour)}, "", true, RefundPending},
		{"registration reason on a booking", "booking", purchaseFacts{Status: "confirmed", PaidAt: &paid, Terms: terms, DBNow: reviewed},
			opsCancel{Reason: "health_or_travel", Basis: "customer_request", Channel: "email", RequestedAt: at(time.Hour)}, "bad_request", false, ""},
		{"free purchase owes nothing", "registration", purchaseFacts{Status: "paid", PaidAt: &paid, Terms: terms, DBNow: reviewed}, email(time.Hour), "", true, RefundNotApplicable},
		{"already cancelled", "registration", purchaseFacts{Status: "cancelled", PaidAt: &paid, Terms: terms, DBNow: reviewed}, email(time.Hour), "cannot_cancel", false, ""},
		{"draft", "registration", purchaseFacts{Status: "pending", Terms: terms, DBNow: reviewed}, email(time.Hour), "cannot_cancel", false, ""},
	}
	for _, c := range cases {
		out, err := DecideOpsCancel(c.kind, c.facts, c.req)
		if apiCode(err) != c.code {
			t.Errorf("%s: code %q want %q (%v)", c.name, apiCode(err), c.code, err)
			continue
		}
		if err == nil && (out.Refundable != c.refundable || out.RefundStatus != c.status || out.Decision == "") {
			t.Errorf("%s: %+v", c.name, out)
		}
	}
	// The recorded request time is the ORIGINAL submission, not the review.
	out, _ := DecideOpsCancel("registration", reg, email(47*time.Hour))
	if !out.RequestedAt.Equal(paid.Add(47*time.Hour)) || out.RefundAmount != 3 {
		t.Errorf("recorded %+v", out)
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
