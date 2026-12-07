package registrations

import (
	"context"
	"crypto/rand"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/iig/stagex/backend/internal/coupons"
	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/platform/sales"
)

// CouponValidator is the slice of the coupons service this package needs. Using
// a narrow interface keeps the dependency explicit and the service testable.
type CouponValidator interface {
	Validate(ctx context.Context, code string, subtotal float64, eventID string) (coupons.ValidationResult, error)
}

// DefaultDraftTTL is how long a registration draft reserves its places and
// stays payable. It mirrors the seat-hold default (SEAT_HOLD_TTL).
const DefaultDraftTTL = 15 * time.Minute

// Service orchestrates a registration: resolve → eligibility → price → persist.
type Service struct {
	repo     Repository
	coupons  CouponValidator
	sales    *sales.Gate // nil = collections closed
	draftTTL time.Duration
	now      func() time.Time
}

// UseSales wires the server-side collections switch. Without it, Create
// refuses every new registration.
func (s *Service) UseSales(g *sales.Gate) { s.sales = g }

// UseDraftTTL overrides DefaultDraftTTL (REGISTRATION_DRAFT_TTL).
func (s *Service) UseDraftTTL(d time.Duration) {
	if d > 0 {
		s.draftTTL = d
	}
}

// NewService builds a registrations Service.
func NewService(repo Repository, cv CouponValidator) *Service {
	return &Service{repo: repo, coupons: cv, draftTTL: DefaultDraftTTL, now: time.Now}
}

// Create validates every requested entry, prices the order (applying a coupon
// if given) and returns the family's payable draft for that selection. It
// starts a purchase, so it is refused while collections are closed.
//
// Inside one transaction holding the event's capacity lock:
//  1. an unexpired draft with the SAME selection (people, categories, coupon
//     and total) is returned as is, so refresh, double-click and back/forward
//     never stack drafts and an open payment order survives;
//  2. any other active draft of this family for the event is discarded,
//     releasing its places (a changed selection replaces the old one);
//  3. a person who already holds an active entry in a category is refused
//     (409 already_registered);
//  4. the event must have room for every entry (409 event_full), counted by
//     the one shared rule in v_event_capacity, which offline entries use too.
func (s *Service) Create(ctx context.Context, familyID string, req createRequest) (*Registration, error) {
	if err := s.sales.Require(); err != nil {
		return nil, err
	}
	reg, err := s.price(ctx, familyID, req)
	if err != nil {
		return nil, err
	}
	var out *Registration
	err = s.repo.WithEventLock(ctx, familyID, reg.EventID, func(st DraftStore) error {
		drafts, err := st.ActiveDrafts(ctx)
		if err != nil {
			return err
		}
		var stale []string
		for i := range drafts {
			if out == nil && sameSelection(&drafts[i], reg) {
				out = &drafts[i]
				continue
			}
			stale = append(stale, drafts[i].ID)
		}
		if err := st.Discard(ctx, stale); err != nil {
			return err
		}
		if out != nil {
			return nil
		}
		clash, err := st.Conflict(ctx, reg.Entries)
		if err != nil {
			return err
		}
		if clash != "" {
			return httpx.NewError(409, "already_registered", clash)
		}
		room, err := st.Claim(ctx, len(reg.Entries))
		if err != nil {
			return err
		}
		if !room {
			return httpx.NewError(409, "event_full", "this event has no places left for that many participants")
		}
		if err := st.Insert(ctx, reg, s.draftTTL); err != nil {
			return err
		}
		out = reg
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Discard abandons an unpaid draft and releases its places at once. It works
// while collections are closed: letting go of a place is never a purchase.
// A payment captured later for a discarded draft is filed for refund by the
// payments service, never silently honoured.
func (s *Service) Discard(ctx context.Context, familyID, regID string) (string, error) {
	if !uuidPattern.MatchString(regID) {
		return "", httpx.ErrNotFound("registration not found")
	}
	return s.repo.Discard(ctx, familyID, regID)
}

// Cancel cancels the family's paid registration (see cancel.go for the
// provisional policy). Like Discard it works while collections are closed:
// giving a place back is never a purchase.
func (s *Service) Cancel(ctx context.Context, familyID, regID string, req CancelRequest) (*Cancellation, error) {
	if !uuidPattern.MatchString(regID) {
		return nil, httpx.ErrNotFound("registration not found")
	}
	req, err := ValidateCancelRequest(req)
	if err != nil {
		return nil, err
	}
	return s.repo.Cancel(ctx, familyID, regID, req, s.now())
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// sameSelection reports whether an existing draft is exactly what the family
// is asking for again: same coupon, same total and the same set of
// (person, category) pairs, in any order.
func sameSelection(draft, want *Registration) bool {
	if draft.CouponCode != want.CouponCode || draft.Total != want.Total || len(draft.Entries) != len(want.Entries) {
		return false
	}
	pairs := map[[2]string]int{}
	for _, en := range draft.Entries {
		pairs[[2]string{en.PersonID, en.EventCategoryID}]++
	}
	for _, en := range want.Entries {
		k := [2]string{en.PersonID, en.EventCategoryID}
		if pairs[k] == 0 {
			return false
		}
		pairs[k]--
	}
	return true
}

// Quote returns exactly what Create would charge — same eligibility, entries
// and coupon rules — without persisting anything. It works while collections
// are closed so the purchase summary stays reviewable. Entry codes are left
// blank because nothing has been registered.
func (s *Service) Quote(ctx context.Context, familyID string, req createRequest) (*Registration, error) {
	reg, err := s.price(ctx, familyID, req)
	if err != nil {
		return nil, err
	}
	for i := range reg.Entries {
		reg.Entries[i].EntryCode = ""
	}
	return reg, nil
}

func (s *Service) price(ctx context.Context, familyID string, req createRequest) (*Registration, error) {
	if req.EventID == "" {
		return nil, httpx.ErrBadRequest("eventId is required")
	}
	if len(req.Entries) == 0 {
		return nil, httpx.ErrBadRequest("select at least one participant")
	}

	// Resolve each requested entry into a full context. One checkout may
	// enter a person in several categories, but never twice in one.
	contexts := make([]entryContext, 0, len(req.Entries))
	seen := map[createEntryInput]bool{}
	for _, in := range req.Entries {
		if seen[in] {
			return nil, httpx.ErrBadRequest("each participant can be entered in a category only once")
		}
		seen[in] = true
		ec, err := s.repo.LoadEntryContext(ctx, familyID, in.PersonID, in.EventCategoryID)
		if err != nil {
			return nil, err
		}
		if ec == nil {
			return nil, httpx.ErrBadRequest("unknown participant or category selection")
		}
		contexts = append(contexts, *ec)
	}

	// Pure eligibility + subtotal evaluation (unit-tested independently).
	entries, subtotal, err := evaluate(req.EventID, contexts, s.now())
	if err != nil {
		return nil, err
	}

	// Apply coupon, if any.
	discount := 0.0
	code := strings.ToUpper(strings.TrimSpace(req.CouponCode))
	if code != "" {
		res, cerr := s.coupons.Validate(ctx, code, subtotal, req.EventID)
		if cerr != nil {
			return nil, cerr
		}
		if !res.Valid {
			return nil, httpx.ErrBadRequest("coupon: " + res.Reason)
		}
		discount = res.Discount
	}

	reg := &Registration{
		FamilyID:   familyID,
		EventID:    req.EventID,
		Status:     "pending",
		CouponCode: code,
		Subtotal:   round2(subtotal),
		Discount:   round2(discount),
		Total:      round2(subtotal - discount),
		Entries:    entries,
	}
	return reg, nil
}

// evaluate is the pure core: it verifies all entries belong to the same event,
// checks each person's age against the category's age band, generates entry
// codes and sums the subtotal. It has no I/O so it is fully unit-testable.
func evaluate(eventID string, ctxs []entryContext, now time.Time) ([]Entry, float64, error) {
	var subtotal float64
	entries := make([]Entry, 0, len(ctxs))
	for _, c := range ctxs {
		if c.EventID != eventID {
			return nil, 0, httpx.ErrBadRequest("all entries must belong to the same event")
		}
		age := ageAt(c.PersonDOB, now)
		if age < c.MinAge || age > c.MaxAge {
			return nil, 0, httpx.ErrBadRequest(fmt.Sprintf(
				"%s (age %d) is not eligible for %s — allowed ages %d-%d",
				c.PersonName, age, c.CategoryName, c.MinAge, c.MaxAge))
		}
		code, err := entryCode()
		if err != nil {
			return nil, 0, httpx.ErrInternal("could not generate entry code")
		}
		entries = append(entries, Entry{
			PersonID:        c.PersonID,
			PersonName:      c.PersonName,
			EventCategoryID: c.EventCatID,
			CategoryName:    c.CategoryName,
			EntryCode:       code,
			Fee:             c.Fee,
		})
		subtotal += c.Fee
	}
	return entries, subtotal, nil
}

// ageAt returns completed years for dob as of now.
func ageAt(dob, now time.Time) int {
	years := now.Year() - dob.Year()
	if now.YearDay() < dob.YearDay() {
		years--
	}
	if years < 0 {
		years = 0
	}
	return years
}

// entryCode returns a human-friendly unique-ish code like "SX-48213".
func entryCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(90000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("SX-%05d", n.Int64()+10000), nil
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }
