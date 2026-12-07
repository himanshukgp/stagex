package registrations

import (
	"errors"
	"fmt"

	"context"
	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/platform/sales"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/coupons"
)

var fixedNow = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

func dob(age int) time.Time {
	return time.Date(fixedNow.Year()-age, 1, 1, 0, 0, 0, 0, time.UTC)
}

func TestEvaluateEligibility(t *testing.T) {
	// Age 10 into a 9-12 band → eligible.
	ok := []entryContext{{
		PersonID: "p1", PersonName: "Diya", PersonDOB: dob(10),
		EventCatID: "ec1", CategoryName: "Classical Dance", EventID: "evt1",
		MinAge: 9, MaxAge: 12, Fee: 499,
	}}
	entries, subtotal, err := evaluate("evt1", ok, fixedNow)
	if err != nil {
		t.Fatalf("expected eligible, got %v", err)
	}
	if len(entries) != 1 || subtotal != 499 {
		t.Fatalf("unexpected entries/subtotal: %v %v", entries, subtotal)
	}
	if entries[0].EntryCode == "" {
		t.Fatal("expected an entry code to be generated")
	}

	// Age 10 into a 13-16 band → not eligible.
	bad := []entryContext{{
		PersonID: "p1", PersonName: "Diya", PersonDOB: dob(10),
		EventCatID: "ec2", CategoryName: "Folk Dance", EventID: "evt1",
		MinAge: 13, MaxAge: 16, Fee: 499,
	}}
	if _, _, err := evaluate("evt1", bad, fixedNow); err == nil {
		t.Fatal("expected ineligible age error")
	}

	// Entry belonging to a different event → error.
	mixed := []entryContext{{
		PersonID: "p1", PersonDOB: dob(10), EventID: "evtX",
		MinAge: 0, MaxAge: 200, Fee: 100,
	}}
	if _, _, err := evaluate("evt1", mixed, fixedNow); err == nil {
		t.Fatal("expected cross-event error")
	}
}

// ---- fakes for Create ----

// fakeRepo is an in-memory draft store with a fixed capacity. Everything
// happens under one goroutine, so WithEventLock needs no real lock.
type fakeRepo struct {
	ctxs      map[string]*entryContext // key: personID+"|"+ecID
	created   *Registration
	drafts    []Registration // active drafts, newest first
	discarded []string
	taken     map[[2]string]bool // person|category pairs already registered
	room      int                // places left; 0 = unlimited
	inserts   int
	cancelled []CancelRequest
}

func (f *fakeRepo) LoadEntryContext(_ context.Context, _, personID, ecID string) (*entryContext, error) {
	return f.ctxs[personID+"|"+ecID], nil
}
func (f *fakeRepo) WithEventLock(_ context.Context, _, _ string, fn func(DraftStore) error) error {
	return fn(fakeStore{f})
}
func (f *fakeRepo) Discard(context.Context, string, string) (string, error) { return "discarded", nil }
func (f *fakeRepo) Cancel(_ context.Context, _, regID string, req CancelRequest, _ time.Time) (*Cancellation, error) {
	f.cancelled = append(f.cancelled, req)
	return &Cancellation{RegistrationID: regID, Status: "cancelled"}, nil
}
func (f *fakeRepo) ActiveDrafts(context.Context) ([]Registration, error) {
	return append([]Registration(nil), f.drafts...), nil
}
func (f *fakeRepo) Conflict(_ context.Context, entries []Entry) (string, error) {
	for _, en := range entries {
		if f.taken[[2]string{en.PersonID, en.EventCategoryID}] {
			return en.PersonName + " is already registered", nil
		}
	}
	return "", nil
}
func (f *fakeRepo) Claim(_ context.Context, n int) (bool, error) {
	return f.room == 0 || n <= f.room, nil
}
func (f *fakeRepo) Insert(_ context.Context, reg *Registration, ttl time.Duration) error {
	f.inserts++
	reg.ID = fmt.Sprintf("reg-%d", f.inserts)
	reg.CreatedAt = fixedNow
	exp := fixedNow.Add(ttl)
	reg.ExpiresAt = &exp
	for i := range reg.Entries {
		reg.Entries[i].ID = "entry-" + reg.Entries[i].PersonID
	}
	f.created = reg
	return nil
}

// DraftStore.Discard: remove the drafts from the active list.
func (f *fakeRepo) discardDrafts(ids []string) {
	keep := f.drafts[:0]
	for _, d := range f.drafts {
		gone := false
		for _, id := range ids {
			gone = gone || d.ID == id
		}
		if !gone {
			keep = append(keep, d)
		}
	}
	f.drafts = keep
	f.discarded = append(f.discarded, ids...)
}

type fakeStore struct{ *fakeRepo }

func (s fakeStore) Discard(_ context.Context, ids []string) error {
	s.discardDrafts(ids)
	return nil
}

func newFakeRepo(ctxs map[string]*entryContext) *fakeRepo {
	return &fakeRepo{ctxs: ctxs, taken: map[[2]string]bool{}}
}

// fakeCoupon implements CouponValidator.
type fakeCoupon struct{ discount float64 }

func (f fakeCoupon) Validate(_ context.Context, code string, subtotal float64, _ string) (coupons.ValidationResult, error) {
	if code == "GOOD" {
		return coupons.ValidationResult{Code: code, Valid: true, Discount: f.discount, Total: subtotal - f.discount}, nil
	}
	return coupons.ValidationResult{Code: code, Valid: false, Reason: "bad code"}, nil
}

func TestCreateWithCoupon(t *testing.T) {
	repo := &fakeRepo{ctxs: map[string]*entryContext{
		"p1|ec1": {PersonID: "p1", PersonName: "Diya", PersonDOB: dob(10), EventCatID: "ec1", CategoryName: "Dance", EventID: "evt1", MinAge: 9, MaxAge: 12, Fee: 499},
		"p2|ec1": {PersonID: "p2", PersonName: "Kabir", PersonDOB: dob(11), EventCatID: "ec1", CategoryName: "Dance", EventID: "evt1", MinAge: 9, MaxAge: 12, Fee: 499},
	}}
	svc := NewService(repo, fakeCoupon{discount: 100})
	svc.UseSales(sales.NewGate(true, "mock"))
	svc.now = func() time.Time { return fixedNow }

	reg, err := svc.Create(context.Background(), "fam1", createRequest{
		EventID:    "evt1",
		CouponCode: "GOOD",
		Entries: []createEntryInput{
			{PersonID: "p1", EventCategoryID: "ec1"},
			{PersonID: "p2", EventCategoryID: "ec1"},
		},
	})
	if err != nil {
		t.Fatalf("create failed: %v", err)
	}
	if reg.Subtotal != 998 || reg.Discount != 100 || reg.Total != 898 {
		t.Fatalf("pricing wrong: %+v", reg)
	}
	if len(reg.Entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(reg.Entries))
	}
}

func TestCreateRejectsBadCoupon(t *testing.T) {
	repo := &fakeRepo{ctxs: map[string]*entryContext{
		"p1|ec1": {PersonID: "p1", PersonName: "Diya", PersonDOB: dob(10), EventCatID: "ec1", CategoryName: "Dance", EventID: "evt1", MinAge: 9, MaxAge: 12, Fee: 499},
	}}
	svc := NewService(repo, fakeCoupon{})
	svc.UseSales(sales.NewGate(true, "mock"))
	svc.now = func() time.Time { return fixedNow }
	_, err := svc.Create(context.Background(), "fam1", createRequest{
		EventID:    "evt1",
		CouponCode: "BAD",
		Entries:    []createEntryInput{{PersonID: "p1", EventCategoryID: "ec1"}},
	})
	if err == nil {
		t.Fatal("expected bad coupon to fail the registration")
	}
}

func TestCreateRequiresEntries(t *testing.T) {
	svc := NewService(&fakeRepo{ctxs: map[string]*entryContext{}}, fakeCoupon{})
	svc.UseSales(sales.NewGate(true, "mock"))
	if _, err := svc.Create(context.Background(), "fam1", createRequest{EventID: "evt1"}); err == nil {
		t.Fatal("expected error for no entries")
	}
}

// With collections closed (the default) nothing is persisted, but Quote prices
// the same selection exactly as Create would.
func TestClosedCollectionsQuoteWithoutPersisting(t *testing.T) {
	repo := &fakeRepo{ctxs: map[string]*entryContext{
		"p1|ec1": {PersonID: "p1", PersonName: "Diya", PersonDOB: dob(10), EventCatID: "ec1", CategoryName: "Dance", EventID: "evt1", MinAge: 9, MaxAge: 12, Fee: 499},
	}}
	svc := NewService(repo, fakeCoupon{discount: 100})
	svc.now = func() time.Time { return fixedNow }
	req := createRequest{EventID: "evt1", CouponCode: "GOOD", Entries: []createEntryInput{{PersonID: "p1", EventCategoryID: "ec1"}}}
	var apiErr *httpx.APIError
	if _, err := svc.Create(context.Background(), "fam1", req); !errors.As(err, &apiErr) || apiErr.Code != "sales_closed" {
		t.Fatalf("closed collections created a registration: %v", err)
	}
	q, err := svc.Quote(context.Background(), "fam1", req)
	if err != nil || q.Total != 399 || q.ID != "" || q.Entries[0].EntryCode != "" {
		t.Fatalf("quote %+v: %v", q, err)
	}
}

// ---- draft rules (gap analysis #4, #5, A1) ----

func draftSvc(repo *fakeRepo) *Service {
	svc := NewService(repo, fakeCoupon{discount: 100})
	svc.UseSales(sales.NewGate(true, "mock"))
	svc.now = func() time.Time { return fixedNow }
	return svc
}

func twoPeople() map[string]*entryContext {
	return map[string]*entryContext{
		"p1|ec1": {PersonID: "p1", PersonName: "Diya", PersonDOB: dob(10), EventCatID: "ec1", CategoryName: "Dance", EventID: "evt1", MinAge: 9, MaxAge: 12, Fee: 499},
		"p2|ec1": {PersonID: "p2", PersonName: "Kabir", PersonDOB: dob(11), EventCatID: "ec1", CategoryName: "Dance", EventID: "evt1", MinAge: 9, MaxAge: 12, Fee: 499},
	}
}

func apiCode(err error) string {
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

// The same selection returns the same draft; a changed one replaces it.
func TestSameSelectionReusesDraftAndChangeReplacesIt(t *testing.T) {
	repo := newFakeRepo(twoPeople())
	svc := draftSvc(repo)
	both := createRequest{EventID: "evt1", Entries: []createEntryInput{{"p1", "ec1"}, {"p2", "ec1"}}}
	first, err := svc.Create(context.Background(), "fam1", both)
	if err != nil {
		t.Fatal(err)
	}
	if first.ExpiresAt == nil || !first.ExpiresAt.Equal(fixedNow.Add(DefaultDraftTTL)) {
		t.Fatalf("draft deadline %v", first.ExpiresAt)
	}
	repo.drafts = []Registration{*first}
	// Same people in the other order: the same draft, nothing inserted.
	again, err := svc.Create(context.Background(), "fam1", createRequest{EventID: "evt1", Entries: []createEntryInput{{"p2", "ec1"}, {"p1", "ec1"}}})
	if err != nil || again.ID != first.ID || repo.inserts != 1 || len(repo.discarded) != 0 {
		t.Fatalf("reuse: %v %v inserts=%d discarded=%v", again, err, repo.inserts, repo.discarded)
	}
	// A coupon changes the selection: the old draft is discarded.
	changed, err := svc.Create(context.Background(), "fam1", createRequest{EventID: "evt1", CouponCode: "good", Entries: both.Entries})
	if err != nil || changed.ID == first.ID || len(repo.discarded) != 1 || repo.discarded[0] != first.ID {
		t.Fatalf("replace: %v %v discarded=%v", changed, err, repo.discarded)
	}
}

func TestDraftRefusesDuplicatesAndFullEvents(t *testing.T) {
	repo := newFakeRepo(twoPeople())
	svc := draftSvc(repo)
	dup := createRequest{EventID: "evt1", Entries: []createEntryInput{{"p1", "ec1"}, {"p1", "ec1"}}}
	if _, err := svc.Create(context.Background(), "fam1", dup); apiCode(err) != "bad_request" {
		t.Fatalf("same person twice in one checkout: %v", err)
	}
	if _, err := svc.Quote(context.Background(), "fam1", dup); err == nil {
		t.Fatal("quote accepted a duplicate entry")
	}
	repo.taken[[2]string{"p1", "ec1"}] = true
	one := createRequest{EventID: "evt1", Entries: []createEntryInput{{"p1", "ec1"}}}
	if _, err := svc.Create(context.Background(), "fam1", one); apiCode(err) != "already_registered" {
		t.Fatalf("already registered: %v", err)
	}
	repo.taken = map[[2]string]bool{}
	repo.room = 1
	if _, err := svc.Create(context.Background(), "fam1", createRequest{EventID: "evt1", Entries: []createEntryInput{{"p1", "ec1"}, {"p2", "ec1"}}}); apiCode(err) != "event_full" {
		t.Fatalf("two entries into one place: %v", err)
	}
	if repo.inserts != 0 {
		t.Fatal("a refused draft was stored")
	}
}

func TestDiscardRejectsMalformedID(t *testing.T) {
	if _, err := draftSvc(newFakeRepo(nil)).Discard(context.Background(), "fam1", "not-a-uuid"); apiCode(err) != "not_found" {
		t.Fatal(err)
	}
}
