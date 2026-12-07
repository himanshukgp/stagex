package payments

import (
	"context"
	"crypto/rand"
	"fmt"
	"math/big"
	"time"

	"github.com/iig/stagex/backend/internal/paymentexceptions"
	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"github.com/iig/stagex/backend/internal/platform/sales"
)

// Provider is the local development payment provider.
type Provider interface {
	Name() string
	CreateOrder(amount float64) (orderRef string, err error)
}

type gateway interface {
	KeyID() string
	CreateOrder(context.Context, int64, string) (string, error)
	VerifyCheckout(string, razorpay.Proof) bool
	Captured(context.Context, string, string, int64) error
}

type Service struct {
	repo     Repository
	provider Provider
	gateway  gateway
	sales    *sales.Gate // nil = collections closed
	now      func() time.Time
}

// UseSales wires the server-side collections switch. While closed, no order is
// created or handed out, but callbacks and webhooks still settle orders that
// are already open.
func (s *Service) UseSales(g *sales.Gate) { s.sales = g }

// SalesStatus is the public GET /api/payments/status answer.
func (s *Service) SalesStatus() sales.Status { return s.sales.Status() }

func NewService(repo Repository, provider Provider) *Service {
	return &Service{repo: repo, provider: provider, now: time.Now}
}

func (s *Service) UseRazorpay(client *razorpay.Client) {
	if client != nil {
		s.gateway = client
	}
}

// The registration row serializes retries across API instances. The server only
// returns a provider order after its registration association has committed.
func (s *Service) CreateOrder(ctx context.Context, familyID, regID string) (*Order, error) {
	if regID == "" {
		return nil, httpx.ErrBadRequest("registrationId is required")
	}
	// Handing out an existing open order would also let a new payment start,
	// so a closed gate refuses both.
	if err := s.sales.Require(); err != nil {
		return nil, err
	}
	var order *Order
	err := s.repo.WithRegistration(ctx, regID, familyID, func(reg *regInfo, l ledger) error {
		if reg.Status != "pending" && reg.Status != "held" {
			return httpx.ErrConflict("registration is not open for payment")
		}
		// An expired draft no longer holds its places, so it cannot start (or
		// resume) a payment, even if the event still has room: the family
		// starts again and the capacity check runs afresh.
		if reg.Expired {
			return errDraftExpired()
		}
		var paise int64
		if reg.Total != 0 {
			var err error
			paise, err = razorpay.Paise(reg.Total)
			if err != nil {
				return httpx.ErrBadRequest("registration amount is invalid")
			}
		}
		open, err := l.CheckoutOrder(ctx, "")
		if err != nil {
			return err
		}
		if open != nil {
			if s.gateway == nil || open.Amount != reg.Total {
				return httpx.ErrConflict("existing payment order does not match this checkout")
			}
			order = s.orderDetails(*open, paise)
			return nil
		}
		count, err := l.AttemptCount(ctx)
		if err != nil {
			return err
		}
		if count >= maxAttempts {
			return httpx.NewError(429, "payment_locked", "maximum payment attempts reached — try a different method or contact support")
		}
		p := paymentRecord{Amount: reg.Total, Attempt: count + 1, Status: "created"}
		switch {
		case s.gateway == nil:
			p.Provider = s.provider.Name()
			p.OrderRef, err = s.provider.CreateOrder(reg.Total)
		case paise == 0:
			p.Provider = "free"
			p.OrderRef = "free_" + regID
		default:
			p.Provider = "razorpay"
			p.OrderRef, err = s.gateway.CreateOrder(ctx, paise, regID)
		}
		if err != nil {
			return httpx.NewError(502, "order_unavailable", "could not create payment order")
		}
		if err := l.Create(ctx, p); err != nil {
			return err
		}
		order = s.orderDetails(p, paise)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

func (s *Service) orderDetails(p paymentRecord, paise int64) *Order {
	order := &Order{OrderRef: p.OrderRef, Amount: p.Amount, AmountPaise: paise, Currency: "INR", Attempt: p.Attempt, Provider: p.Provider}
	if p.Provider == "razorpay" {
		order.KeyID = s.gateway.KeyID()
		order.Mode = s.sales.Mode()
	}
	return order
}

func (s *Service) Verify(ctx context.Context, familyID, regID string, proof razorpay.Proof) (*ConfirmResult, error) {
	if s.gateway == nil {
		return nil, httpx.ErrConflict("Razorpay checkout is disabled")
	}
	if regID == "" || proof.OrderID == "" {
		return nil, httpx.ErrBadRequest("registrationId and razorpayOrderId are required")
	}
	return s.settle(ctx, familyID, regID, proof, false)
}

// SettleWebhook is called after the webhook handler authenticates the raw event.
func (s *Service) SettleWebhook(ctx context.Context, orderID, paymentID string) (bool, error) {
	if s.gateway == nil || orderID == "" || paymentID == "" {
		return false, nil
	}
	regID, familyID, err := s.repo.OwnerByGatewayOrder(ctx, orderID)
	if err != nil || regID == "" {
		return false, err
	}
	_, err = s.settle(ctx, familyID, regID, razorpay.Proof{OrderID: orderID, PaymentID: paymentID}, true)
	return true, err
}

// settle applies one payment to one registration. Both the signed browser
// callback and the authenticated webhook converge here, inside one locked
// registration transaction, so they produce a single transition between them.
//
// Decision order:
//  1. the proof must name a stored order of this registration (and, for the
//     browser, carry a valid signature over that stored order);
//  2. a replay of the payment that already settled the order is a no-op;
//  3. otherwise the Payments API must show a full INR capture of the stored
//     amount — a not-yet-captured payment is "pending", not an error;
//  4. captured money for a registration that can no longer take it (already
//     paid by another payment, cancelled or discarded, or repriced) is filed
//     as ONE payment exception for Ops to refund, and the buyer is told so;
//  5. a capture that lands after the draft EXPIRED is honoured only if its
//     places can be claimed again (room, and no duplicate entry since);
//     otherwise it too becomes a refund exception;
//  6. otherwise the order and registration are marked paid.
func (s *Service) settle(ctx context.Context, familyID, regID string, proof razorpay.Proof, webhook bool) (*ConfirmResult, error) {
	result := &ConfirmResult{Status: "paid", RegistrationID: regID}
	err := s.repo.WithRegistration(ctx, regID, familyID, func(reg *regInfo, l ledger) error {
		p, err := l.CheckoutOrder(ctx, proof.OrderID)
		if err != nil {
			return err
		}
		if p == nil {
			return httpx.ErrNotFound("payment order not found")
		}
		result.Attempt = p.Attempt
		open := (reg.Status == "pending" || reg.Status == "held") && p.Status == "created"
		switch p.Provider {
		case "free":
			if webhook || reg.Total != 0 || p.Amount != 0 || proof.PaymentID != "" || proof.Signature != "" {
				return httpx.ErrBadRequest("invalid free checkout")
			}
			if reg.Status == "paid" && p.Status == "success" {
				return nil
			}
			if !open {
				return httpx.ErrConflict("payment order cannot be settled")
			}
			if err := l.MarkPaid(ctx, *p, ""); err != nil {
				return err
			}
			return l.SetRegistrationStatus(ctx, "paid", nil)
		case "razorpay":
			if proof.PaymentID == "" || (!webhook && !s.gateway.VerifyCheckout(p.OrderRef, proof)) {
				return httpx.ErrBadRequest("invalid checkout proof")
			}
		default:
			return httpx.ErrBadRequest("unexpected payment provider")
		}

		// A replay of the payment that settled this order changes nothing. If the
		// registration has since moved on (e.g. cancelled), report where it is.
		if p.Status == "success" && p.PaymentID == proof.PaymentID {
			result.Status = reg.Status
			return nil
		}
		paise, err := razorpay.Paise(p.Amount)
		if err != nil {
			return httpx.ErrConflict("invalid stored payment amount")
		}
		if err = s.gateway.Captured(ctx, p.OrderRef, proof.PaymentID, paise); err != nil {
			return razorpay.SettlementError(err)
		}

		// The money is captured. Either it pays for this registration, or it is
		// owed back.
		reason := ""
		switch {
		case p.Status == "success" || reg.Status == "paid":
			reason = paymentexceptions.ReasonAlreadyPaid
		case !open:
			reason = paymentexceptions.ReasonPurchaseClosed
		case p.Amount != reg.Total:
			reason = paymentexceptions.ReasonTotalChanged
		case reg.Expired:
			ok, err := l.Revive(ctx)
			if err != nil {
				return err
			}
			if !ok {
				reason = paymentexceptions.ReasonDraftExpired
			}
		}
		if reason != "" {
			result.Status = "refund_due"
			return l.FileException(ctx, *p, proof.PaymentID, reason)
		}
		if err := l.MarkPaid(ctx, *p, proof.PaymentID); err != nil {
			return err
		}
		return l.SetRegistrationStatus(ctx, "paid", nil)
	})
	if err != nil {
		return nil, err
	}
	// The exception is committed; only now report it, so the record survives.
	if result.Status == "refund_due" {
		return nil, paymentexceptions.ErrRefundDue()
	}
	return result, nil
}

// Confirm records a simulated payment outcome in development mode.
func (s *Service) Confirm(ctx context.Context, familyID, regID string, success bool) (*ConfirmResult, error) {
	if s.gateway != nil {
		return nil, httpx.ErrForbidden("mock payment confirmation is disabled")
	}
	if regID == "" {
		return nil, httpx.ErrBadRequest("registrationId is required")
	}
	// A mock confirmation IS the collection, so it obeys the gate.
	if err := s.sales.Require(); err != nil {
		return nil, err
	}
	res := &ConfirmResult{RegistrationID: regID}
	err := s.repo.WithRegistration(ctx, regID, familyID, func(reg *regInfo, l ledger) error {
		if reg.Status == "paid" {
			res.Status = "paid"
			return nil
		}
		if reg.Status != "pending" && reg.Status != "held" {
			return httpx.ErrConflict("registration is not open for payment")
		}
		if reg.Expired {
			return errDraftExpired()
		}
		open, err := l.CheckoutOrder(ctx, "")
		if err != nil {
			return err
		}
		if open != nil {
			return httpx.ErrConflict("registration has an open gateway checkout")
		}
		count, err := l.AttemptCount(ctx)
		if err != nil {
			return err
		}
		res.Attempt = count
		if success {
			if err := l.MarkMockPaymentsPaid(ctx); err != nil {
				return err
			}
			res.Status = "paid"
			return l.SetRegistrationStatus(ctx, "paid", nil)
		}
		hold := s.now().Add(holdWindow)
		res.Status = "failed"
		res.AttemptsLeft = maxAttempts - count
		if res.AttemptsLeft <= 0 {
			res.Status = "locked"
			res.AttemptsLeft = 0
		}
		return l.SetRegistrationStatus(ctx, "held", &hold)
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

func errDraftExpired() error {
	return httpx.NewError(409, "draft_expired", "this registration expired before payment — start again from the event page")
}

type MockProvider struct{}

func (MockProvider) Name() string { return "mock" }
func (MockProvider) CreateOrder(_ float64) (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000_000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("order_mock_%09d", n.Int64()), nil
}
