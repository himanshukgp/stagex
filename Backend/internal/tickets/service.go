package tickets

import (
	"context"
	"errors"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"github.com/jackc/pgx/v5"
	"time"

	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/platform/sales"
)

// CouponValidator is the slice of the coupons service this package needs. Taking
// an interface rather than the concrete service keeps booking testable and
// stops the two domains becoming entangled.
type CouponValidator interface {
	Validate(ctx context.Context, code string, subtotal float64, eventID string) (CouponResult, error)
}

// CouponResult is the discount decision, mirrored locally so this package does
// not import the coupons types.
type CouponResult struct {
	Valid    bool
	Discount float64
	Reason   string
}

// Service orchestrates the booking journey. The rules it applies live in
// logic.go; the transactions live in the repository. This layer's job is
// sequencing them and supplying the clock and configuration.
type Service struct {
	gateway *razorpay.Client
	repo    *Repository
	coupons CouponValidator
	// HoldTTL is how long a selection is protected — the configured window
	// ("15 minutes" by default).
	holdTTL time.Duration
	// paymentGrace extends a hold while a payment is mid-authorisation.
	paymentGrace time.Duration
	// sales is the server-side collections switch; nil means closed.
	sales *sales.Gate
	now   func() time.Time // injectable for deterministic tests
}

// UseSales wires the collections switch. While closed, holds, bookings and new
// payment attempts are refused; confirmations, webhooks, cancellations and
// releases keep working for purchases already in flight.
func (s *Service) UseSales(g *sales.Gate) { s.sales = g }

// QuoteSeats prices a selection exactly as a hold would, without claiming any
// seat, so the checkout summary stays reviewable while collections are closed.
func (s *Service) QuoteSeats(ctx context.Context, eventID string, seatIDs []string, couponCode string) (*Hold, error) {
	if err := ValidateSeatSelection(seatIDs); err != nil {
		return nil, err
	}
	seats, err := s.repo.PriceSeats(ctx, eventID, seatIDs)
	if err != nil {
		return nil, err
	}
	discount := 0.0
	if couponCode != "" {
		res, err := s.coupons.Validate(ctx, couponCode, ComputeTotals(seats, 0).Subtotal, eventID)
		if err != nil {
			return nil, err
		}
		if !res.Valid {
			return nil, httpx.ErrBadRequest("coupon " + couponCode + ": " + res.Reason)
		}
		discount = res.Discount
	}
	return &Hold{EventID: eventID, Seats: seats, Totals: ComputeTotals(seats, discount)}, nil
}

// NewService builds the booking service.
func NewService(repo *Repository, coupons CouponValidator,
	holdTTL, paymentGrace time.Duration) *Service {
	return &Service{
		repo: repo, coupons: coupons,
		holdTTL: holdTTL, paymentGrace: paymentGrace,
		now: time.Now,
	}
}

// SeatMap returns the seat picker for an event, from this family's viewpoint.
func (s *Service) SeatMap(ctx context.Context, eventID, familyID string) (*EventSeatMap, error) {
	m, err := s.repo.SeatMap(ctx, eventID, familyID, s.now(), s.paymentGrace)
	if err != nil {
		return nil, err
	}
	m.HoldMinutes = int(s.holdTTL.Minutes())
	return m, nil
}

// Hold claims the requested seats for this family.
//
// Conflicts come back as a 409 naming the seats, because "someone took A12" is
// something the buyer can act on where "failed" is not.
func (s *Service) Hold(ctx context.Context, eventID, familyID string, seatIDs []string) (*Hold, error) {
	if err := s.sales.Require(); err != nil {
		return nil, err
	}
	if err := ValidateSeatSelection(seatIDs); err != nil {
		return nil, err
	}

	// Selling closes once the event is under way; holding seats for a show that
	// has started would only produce a booking nobody can use or cancel.
	header, err := s.repo.eventHeader(ctx, eventID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	if !EventNotStarted(header.EventStart, now) {
		return nil, httpx.ErrConflict("this event has already started — tickets are no longer on sale")
	}

	groupID, err := NewGroupID()
	if err != nil {
		return nil, err
	}
	expires := HoldDeadline(now, s.holdTTL)

	seats, conflicts, err := s.repo.HoldSeats(
		ctx, eventID, familyID, seatIDs, groupID, expires, now, s.paymentGrace)
	if err != nil {
		return nil, err
	}
	if len(conflicts) > 0 {
		return nil, ConflictError(conflicts)
	}

	return &Hold{
		HoldGroupID: groupID, EventID: eventID, ExpiresAt: expires,
		Seats: seats, Totals: ComputeTotals(seats, 0),
	}, nil
}

// Release drops a hold the buyer walked away from, putting the seats back on
// sale immediately instead of making everyone wait out the window.
func (s *Service) Release(ctx context.Context, eventID, familyID, groupID string) error {
	if groupID == "" {
		return httpx.ErrBadRequest("holdGroupId is required")
	}
	return s.repo.ReleaseGroup(ctx, eventID, familyID, groupID)
}

// Quote re-prices a live hold, optionally with a coupon, without committing to
// anything — this is what the checkout screen shows.
func (s *Service) Quote(ctx context.Context, familyID, groupID, couponCode string) (*Hold, error) {
	now := s.now()
	eventID, seats, expires, err := s.repo.HeldSeatsForGroup(
		ctx, familyID, groupID, now, s.paymentGrace)
	if err != nil {
		return nil, err
	}
	if len(seats) == 0 {
		return nil, httpx.ErrConflict(
			"your seat hold expired — please select your seats again")
	}

	discount := 0.0
	if couponCode != "" {
		subtotal := ComputeTotals(seats, 0).Subtotal
		res, err := s.coupons.Validate(ctx, couponCode, subtotal, eventID)
		if err != nil {
			return nil, err
		}
		if !res.Valid {
			return nil, httpx.ErrBadRequest("coupon " + couponCode + ": " + res.Reason)
		}
		discount = res.Discount
	}

	return &Hold{
		HoldGroupID: groupID, EventID: eventID, ExpiresAt: expires,
		Seats: seats, Totals: ComputeTotals(seats, discount),
	}, nil
}

// CreateBooking turns a live hold into a booking awaiting payment. The seats
// stay held — nothing is sold until the money lands.
func (s *Service) CreateBooking(ctx context.Context, familyID, groupID, couponCode string) (*Booking, error) {
	if err := s.sales.Require(); err != nil {
		return nil, err
	}
	if groupID == "" {
		return nil, httpx.ErrBadRequest("holdGroupId is required")
	}
	quote, err := s.Quote(ctx, familyID, groupID, couponCode)
	if err != nil {
		return nil, err
	}

	id, err := s.repo.CreateBooking(ctx, quote.EventID, familyID, groupID,
		quote.Seats, quote.Totals, couponCode, quote.ExpiresAt)
	if err != nil {
		return nil, err
	}
	return s.Booking(ctx, id, familyID)
}

// StartPayment opens a payment attempt for a booking.
func (s *Service) StartPayment(ctx context.Context, bookingID, familyID string) (*PaymentIntent, error) {
	// Handing back an open order would also let a new payment begin, so a
	// closed gate refuses both.
	if err := s.sales.Require(); err != nil {
		return nil, err
	}
	intent, err := s.repo.StartPayment(ctx, bookingID, familyID, s.now(), s.paymentGrace, s.gateway)
	if err == nil && intent.Provider == "razorpay" {
		intent.Mode = s.sales.Mode()
	}
	return intent, err
}

// UseRazorpay configures the checkout gateway at startup.
func (s *Service) UseRazorpay(client *razorpay.Client) { s.gateway = client }

// Confirm accepts the family checkout callback. For a paid Razorpay order the
// signature binds the browser callback to the persisted order, and the provider
// API confirms that the exact INR amount was captured.
func (s *Service) Confirm(ctx context.Context, bookingID, familyID string, req confirmRequest) (*ConfirmResult, error) {
	ref := req.ProviderRef
	if req.OrderID != "" {
		if ref != "" && req.OrderID != ref {
			return nil, httpx.ErrBadRequest("checkout order does not match providerRef")
		}
		ref = req.OrderID
	}
	if ref == "" {
		return nil, httpx.ErrBadRequest("payment order is required")
	}
	p, err := s.repo.paymentByRef(ctx, ref)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (p.bookingID != bookingID || p.familyID != familyID)) {
		return nil, httpx.ErrNotFound("payment order not found")
	}
	if err != nil {
		return nil, err
	}

	switch {
	case s.gateway == nil && p.provider == "mock":
		return s.repo.applyConfirm(ctx, p, "", req.Success, s.now(), s.paymentGrace)
	case s.gateway != nil && p.provider == "free" && p.amount == 0:
		return s.repo.applyConfirm(ctx, p, "", true, s.now(), s.paymentGrace)
	case s.gateway != nil && p.provider == "razorpay":
		if !s.gateway.VerifyCheckout(p.orderID, req.Proof) {
			return nil, httpx.ErrBadRequest("invalid checkout signature")
		}
		return s.settleCapture(ctx, p, req.PaymentID)
	default:
		return nil, httpx.ErrConflict("the payment provider changed; please start a new booking")
	}
}

// SettleWebhook is invoked only after the webhook handler authenticates the payload.
func (s *Service) SettleWebhook(ctx context.Context, orderID, paymentID string) (bool, error) {
	if s.gateway == nil {
		return false, nil
	}
	p, err := s.repo.paymentByRef(ctx, orderID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && p.provider != "razorpay") {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	_, err = s.settleCapture(ctx, p, paymentID)
	return true, err
}

func (s *Service) settleCapture(ctx context.Context, p bookingPayment, paymentID string) (*ConfirmResult, error) {
	if paymentID != "" && p.settledID == paymentID {
		return s.repo.applyConfirm(ctx, p, paymentID, true, s.now(), s.paymentGrace)
	}
	amount, err := razorpay.Paise(p.amount)
	if err != nil {
		return nil, err
	}
	// Only a full INR capture of the stored order is money StageX can act on.
	// A merely authorized payment is pending, not a failure.
	if err = s.gateway.Captured(ctx, p.orderID, paymentID, amount); err != nil {
		return nil, razorpay.SettlementError(err)
	}
	return s.repo.applyConfirm(ctx, p, paymentID, true, s.now(), s.paymentGrace)
}

// Bookings returns the family's booking history with cancellation eligibility
// already resolved, so the client's button state and the server's answer agree.
func (s *Service) Bookings(ctx context.Context, familyID string) ([]Booking, error) {
	list, err := s.repo.ListBookings(ctx, familyID)
	if err != nil {
		return nil, err
	}
	now := s.now()
	for i := range list {
		s.annotate(&list[i], now)
	}
	return list, nil
}

// Booking returns one booking belonging to this family.
func (s *Service) Booking(ctx context.Context, id, familyID string) (*Booking, error) {
	b, err := s.repo.GetBooking(ctx, id, familyID)
	if err != nil {
		return nil, err
	}
	s.annotate(b, s.now())
	return b, nil
}

// annotate fills in the derived fields the client needs. CanCancel is computed
// with the same function the cancel endpoint enforces, so a button that looks
// enabled always works.
//
// The window is judged on the database clock read with the booking (the
// clock that stamped confirmed_at), falling back to the service clock.
func (s *Service) annotate(b *Booking, now time.Time) {
	if !b.dbNow.IsZero() {
		now = b.dbNow
	}
	ok, why := CanCancel(CancelCheck{
		Status: b.Status, ConfirmedAt: b.ConfirmedAt, Terms: b.Terms, Total: b.Total,
	}, now)
	b.CanCancel = ok
	if !ok {
		b.CannotCancelWhy = why
	}
	b.RefundPolicy = b.Terms.Version
	if b.Terms.Known() && b.ConfirmedAt != nil {
		d := b.Terms.Deadline(*b.ConfirmedAt)
		b.RefundDeadline = &d
	}
}

// Cancel cancels a confirmed booking with a reason, releases its seats and
// records the offline refund owed.
func (s *Service) Cancel(ctx context.Context, bookingID, familyID, reason, note string) (*CancelResult, error) {
	if err := ValidateCancelRequest(reason, note); err != nil {
		return nil, err
	}
	res, err := s.repo.Cancel(ctx, bookingID, familyID, reason, note, s.now())
	if err != nil {
		return nil, err
	}
	s.annotate(res.Booking, s.now())
	return res, nil
}

// Reasons is the closed set of cancellation reasons for the client's dropdown,
// served from the server so the two never drift apart.
func (s *Service) Reasons() []ReasonOption {
	// A fixed order keeps the dropdown stable between requests (Go randomises
	// map iteration), with "other" last because it is the fallback.
	order := []string{
		"change_of_plan", "unable_to_attend", "wrong_seats",
		"duplicate_booking", "travel_issue", "other",
	}
	out := make([]ReasonOption, 0, len(order))
	for _, code := range order {
		if label, ok := CancellationReasons[code]; ok {
			out = append(out, ReasonOption{Code: code, Label: label})
		}
	}
	return out
}

// StartSweeper runs the housekeeping pass on a ticker until ctx is cancelled.
//
// Correctness does not depend on it: every read and claim judges expiry by
// time. It exists so lapsed rows are tidied promptly rather than lingering.
func (s *Service) StartSweeper(ctx context.Context, every time.Duration,
	log interface{ Info(string, ...any) }) {
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				holds, bookings, err := s.repo.SweepExpired(ctx, s.now(), s.paymentGrace)
				if err == nil && (holds > 0 || bookings > 0) {
					log.Info("released expired seat holds",
						"seats", holds, "bookings", bookings)
				}
			}
		}
	}()
}
