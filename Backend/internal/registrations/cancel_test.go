package registrations

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/platform/httpx"
)

func TestCanCancel(t *testing.T) {
	// Event dated 20 Jan; cancellation closes at the start of that day.
	start := time.Date(2027, 1, 20, 0, 0, 0, 0, time.UTC)
	before := time.Date(2027, 1, 19, 23, 59, 0, 0, time.UTC)
	onTheDay := time.Date(2027, 1, 20, 9, 0, 0, 0, time.UTC)
	cases := []struct {
		name   string
		status string
		now    time.Time
		byOps  bool
		want   bool
	}{
		{"paid, night before", "paid", before, false, true},
		{"paid, on the day (ineligible)", "paid", onTheDay, false, false},
		{"paid, on the day, by Ops", "paid", onTheDay, true, true},
		{"already cancelled (repeat)", "cancelled", before, false, false},
		{"already cancelled, Ops repeat", "cancelled", before, true, false},
		{"unpaid draft", "pending", before, false, false},
		{"held draft", "held", before, false, false},
		{"discarded", "discarded", before, false, false},
	}
	for _, c := range cases {
		ok, why := CanCancel(CancelState{Status: c.status, EventStart: start}, c.now, c.byOps)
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
