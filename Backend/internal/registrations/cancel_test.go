package registrations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/refundpolicy"
)

func TestCanCancel(t *testing.T) {
	// The window runs 48 hours from successful payment; the event date plays
	// no part (client policy §2-§3).
	terms := refundpolicy.Terms{Version: "iig-2026-12-07", WindowHours: 48}
	paid := time.Date(2027, 1, 10, 18, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		status string
		paidAt *time.Time
		terms  refundpolicy.Terms
		now    time.Time
		want   bool
	}{
		{"paid, 47h later", "paid", &paid, terms, paid.Add(47 * time.Hour), true},
		{"paid, exactly 48h", "paid", &paid, terms, paid.Add(48 * time.Hour), true},
		{"paid, 48h + 1s", "paid", &paid, terms, paid.Add(48*time.Hour + time.Second), false},
		{"paid before the policy existed", "paid", &paid, refundpolicy.Terms{}, paid.Add(time.Hour), false},
		{"paid, no payment time", "paid", nil, terms, paid, false},
		{"already cancelled (repeat)", "cancelled", &paid, terms, paid.Add(time.Hour), false},
		{"unpaid draft", "pending", nil, terms, paid, false},
		{"held draft", "held", nil, terms, paid, false},
		{"discarded", "discarded", nil, terms, paid, false},
	}
	for _, c := range cases {
		ok, _, why := CanCancel(CancelState{Status: c.status, PaidAt: c.paidAt, Terms: c.terms}, c.now)
		if ok != c.want || (!ok && why == "") {
			t.Errorf("%s: got (%v, %q), want %v", c.name, ok, why, c.want)
		}
	}
}

func TestValidateCancelRequest(t *testing.T) {
	if r, err := ValidateCancelRequest(CancelRequest{Reason: " unable_to_attend ", Note: " exams "}); err != nil ||
		r.Reason != "unable_to_attend" || r.Note != "exams" {
		t.Fatalf("valid reason: %+v %v", r, err)
	}
	for _, bad := range []CancelRequest{{}, {Reason: "wrong_seats"}, {Reason: "other"}, {Reason: "other", Note: string(make([]byte, 501))}} {
		var apiErr *httpx.APIError
		if _, err := ValidateCancelRequest(bad); !errors.As(err, &apiErr) || apiErr.Status != 400 {
			t.Errorf("%+v: want 400, got %v", bad, err)
		}
	}
}

func TestRefundFor(t *testing.T) {
	if s, a := RefundFor(0); s != "not_applicable" || a != 0 {
		t.Errorf("free: %s %v", s, a)
	}
	if s, a := RefundFor(299.999); s != "pending_offline" || a != 300 {
		t.Errorf("paid: %s %v", s, a)
	}
}

func TestServiceCancelValidatesBeforeTheDatabase(t *testing.T) {
	repo := &fakeRepo{}
	svc := draftSvc(repo)
	if _, err := svc.Cancel(context.Background(), "fam", "not-a-uuid", CancelRequest{Reason: "change_of_plan"}); err == nil {
		t.Fatal("malformed id must be 404")
	}
	if _, err := svc.Cancel(context.Background(), "fam", "8768bc2d-b8cc-4052-a372-1d41721bac44", CancelRequest{}); err == nil {
		t.Fatal("missing reason must be refused")
	}
	if len(repo.cancelled) != 0 {
		t.Fatal("invalid requests must not reach the repository")
	}
	if _, err := svc.Cancel(context.Background(), "fam", "8768bc2d-b8cc-4052-a372-1d41721bac44", CancelRequest{Reason: "change_of_plan"}); err != nil {
		t.Fatal(err)
	}
	if len(repo.cancelled) != 1 {
		t.Fatal("valid request must reach the repository once")
	}
}
