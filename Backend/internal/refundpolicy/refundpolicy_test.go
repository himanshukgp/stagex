package refundpolicy

import (
	"errors"
	"testing"
	"time"
)

// The same table lives in AdminBackend/internal/platform/refundpolicy; keep
// them identical.
func TestDecide(t *testing.T) {
	terms := Terms{Version: "iig-2026-12-07", WindowHours: 48}
	paid := time.Date(2027, 1, 10, 18, 30, 0, 0, time.UTC)
	cases := []struct {
		name       string
		terms      Terms
		requested  time.Time
		basis      string
		refundable bool
		err        bool
	}{
		{"1 second after payment", terms, paid.Add(time.Second), BasisCustomerRequest, true, false},
		{"exactly 48h (inclusive)", terms, paid.Add(48 * time.Hour), BasisCustomerRequest, true, false},
		{"48h + 1s", terms, paid.Add(48*time.Hour + time.Second), BasisCustomerRequest, false, false},
		{"5 days later", terms, paid.Add(120 * time.Hour), BasisCustomerRequest, false, false},
		{"organizer cancels after the window", terms, paid.Add(240 * time.Hour), BasisOrganizerCancellation, true, false},
		{"statutory after the window", terms, paid.Add(240 * time.Hour), BasisStatutory, true, false},
		{"request before payment", terms, paid.Add(-time.Minute), BasisCustomerRequest, false, true},
		{"unknown basis", terms, paid, "goodwill", false, true},
		{"legacy purchase, customer request", Terms{}, paid.Add(time.Hour), BasisCustomerRequest, false, true},
		{"legacy purchase, organizer cancellation", Terms{}, paid.Add(time.Hour), BasisOrganizerCancellation, true, false},
	}
	for _, c := range cases {
		d, err := Decide(Request{Terms: c.terms, PaidAt: paid, RequestedAt: c.requested, Basis: c.basis})
		if (err != nil) != c.err || d.Refundable != c.refundable {
			t.Errorf("%s: got (%+v, %v)", c.name, d, err)
		}
		if err == nil && d.Explanation == "" {
			t.Errorf("%s: no explanation", c.name)
		}
	}
	if _, err := Decide(Request{Basis: BasisCustomerRequest, PaidAt: paid, RequestedAt: paid}); !errors.As(err, &ErrNeedsReview{}) {
		t.Errorf("legacy must ask for review, got %v", err)
	}
}

// §4: a request submitted inside the window but reviewed days later is still
// refundable. The review time is simply not an input.
func TestReviewTimeDoesNotMatter(t *testing.T) {
	terms := Terms{Version: "v", WindowHours: 48}
	paid := time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)
	d, err := Decide(Request{Terms: terms, PaidAt: paid, RequestedAt: paid.Add(47 * time.Hour), Basis: BasisCustomerRequest})
	if err != nil || !d.Refundable {
		t.Fatalf("%+v %v", d, err)
	}
}

func TestSelfService(t *testing.T) {
	terms := Terms{Version: "v", WindowHours: 48}
	paid := time.Date(2027, 1, 10, 9, 0, 0, 0, time.UTC)
	if ok, dl, _ := SelfService(terms, paid, paid.Add(48*time.Hour)); !ok || !dl.Equal(paid.Add(48*time.Hour)) {
		t.Error("exactly at the deadline must be allowed")
	}
	if ok, _, why := SelfService(terms, paid, paid.Add(48*time.Hour+time.Second)); ok || why == "" {
		t.Error("after the deadline must be refused with a reason")
	}
	if ok, _, why := SelfService(Terms{}, paid, paid); ok || why == "" {
		t.Error("legacy purchases go to support")
	}
}
