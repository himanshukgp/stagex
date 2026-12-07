package payments

import (
	"context"
	"errors"
	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The signed checkout endpoint must reject booleans from the mock protocol.
func TestVerifyRejectsClientSuccess(t *testing.T) {
	svc := openService(&fakeRepo{})
	mux := http.NewServeMux()
	RegisterRoutes(mux, NewController(svc), func(h http.Handler) http.Handler { return h })
	req := httptest.NewRequest(http.MethodPost, "/api/payments/verify", strings.NewReader(`{"registrationId":"r","success":true}`))
	resp := httptest.NewRecorder()
	mux.ServeHTTP(resp, req)
	if resp.Code != http.StatusBadRequest {
		t.Fatalf("verify accepted unknown protocol or route missing: HTTP %d", resp.Code)
	}
}

func TestCheckoutReusesTwoRupeeOrder(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 2, Status: "pending"}}
	g := &testGateway{}
	s := openService(repo)
	s.gateway = g
	for i := 0; i < 2; i++ {
		order, err := s.CreateOrder(context.Background(), "fam", "reg")
		if err != nil {
			t.Fatal(err)
		}
		if order.Provider != "razorpay" || order.AmountPaise != 200 || order.Amount != 2 || order.KeyID != "test-key" || order.OrderRef != "order_123" {
			t.Fatalf("wrong checkout details: %+v", order)
		}
	}
	if g.creations != 1 || repo.attempts != 1 {
		t.Fatalf("duplicate attempt: gateway=%d, stored=%d", g.creations, repo.attempts)
	}
}

func TestCheckoutRequiresMatchingCapturedPayment(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 2, Status: "pending"}}
	g := &testGateway{}
	s := openService(repo)
	s.gateway = g
	ctx := context.Background()
	if _, err := s.CreateOrder(ctx, "fam", "reg"); err != nil {
		t.Fatal(err)
	}
	p := razorpay.Proof{OrderID: "order_123", PaymentID: "pay_123", Signature: "valid"}
	if _, err := s.Confirm(ctx, "fam", "reg", true); err == nil {
		t.Fatal("mock confirmation enabled")
	}
	for _, bad := range []razorpay.Proof{{OrderID: "order_other", PaymentID: p.PaymentID, Signature: "valid"}, {OrderID: p.OrderID, PaymentID: p.PaymentID, Signature: "bad"}} {
		if _, err := s.Verify(ctx, "fam", "reg", bad); err == nil {
			t.Fatal("accepted unmatched checkout")
		}
	}
	if _, err := s.Verify(ctx, "other", "reg", p); err == nil {
		t.Fatal("accepted wrong owner")
	}
	if _, err := s.Verify(ctx, "fam", "reg", p); err == nil {
		t.Fatal("accepted uncaptured payment")
	}
	if repo.reg.Status != "pending" {
		t.Fatal("failed verification consumed registration")
	}
	g.captured = true
	if found, err := s.SettleWebhook(ctx, "order_unknown", p.PaymentID); found || err != nil {
		t.Fatalf("unrelated webhook: %v %v", found, err)
	}
	if found, err := s.SettleWebhook(ctx, p.OrderID, p.PaymentID); !found || err != nil {
		t.Fatalf("capture webhook: %v %v", found, err)
	}
	if res, err := s.Verify(ctx, "fam", "reg", p); err != nil || res.Status != "paid" {
		t.Fatalf("idempotent checkout: %v %v", res, err)
	}
	if found, err := s.SettleWebhook(ctx, p.OrderID, p.PaymentID); !found || err != nil {
		t.Fatalf("duplicate webhook: %v %v", found, err)
	}
	p.PaymentID = "pay_different"
	if _, err := s.Verify(ctx, "fam", "reg", p); err == nil || len(repo.exceptions) != 0 {
		t.Fatal("accepted, or filed a refund for, an unverified different payment")
	}
}

func TestFreeCheckoutChecksPersistedTotal(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Status: "pending"}}
	g := &testGateway{}
	s := openService(repo)
	s.gateway = g
	ctx := context.Background()
	order, err := s.CreateOrder(ctx, "fam", "reg")
	if err != nil || order.Provider != "free" || order.OrderRef == "" || order.AmountPaise != 0 || g.creations != 0 {
		t.Fatalf("free order: %v %v", order, err)
	}
	p := razorpay.Proof{OrderID: order.OrderRef}
	repo.reg.Total = 2
	if _, err := s.Verify(ctx, "fam", "reg", p); err == nil {
		t.Fatal("accepted non-zero free order")
	}
	repo.reg.Total = 0
	for i := 0; i < 2; i++ {
		if res, err := s.Verify(ctx, "fam", "reg", p); err != nil || res.Status != "paid" {
			t.Fatalf("free checkout: %v %v", res, err)
		}
	}
}

// An expired draft opens no order, but a capture that lands anyway is honoured
// when its place can be re-claimed and filed for refund when it cannot.
func TestExpiredDraftOrderAndLateCapture(t *testing.T) {
	ctx := context.Background()
	p := razorpay.Proof{OrderID: "order_123", PaymentID: "pay_123"}
	for _, revivable := range []bool{true, false} {
		repo := &fakeRepo{reg: &regInfo{Total: 2, Status: "pending"}, revivable: revivable}
		s := openService(repo)
		s.gateway = &testGateway{captured: true}
		if _, err := s.CreateOrder(ctx, "fam", "reg"); err != nil {
			t.Fatal(err)
		}
		repo.reg.Expired = true
		var apiErr *httpx.APIError
		if _, err := s.CreateOrder(ctx, "fam", "reg"); !errors.As(err, &apiErr) || apiErr.Code != "draft_expired" {
			t.Fatalf("expired draft handed out its order: %v", err)
		}
		found, err := s.SettleWebhook(ctx, p.OrderID, p.PaymentID)
		if revivable && (!found || err != nil || repo.reg.Status != "paid" || len(repo.exceptions) != 0) {
			t.Fatalf("revivable late capture: %v %v status=%s", found, err, repo.reg.Status)
		}
		if !revivable && (!found || err == nil || repo.reg.Status != "pending" || len(repo.exceptions) != 1) {
			t.Fatalf("unrevivable late capture: %v %v status=%s exceptions=%v", found, err, repo.reg.Status, repo.exceptions)
		}
	}
}

type testGateway struct {
	creations int
	captured  bool
}

func (*testGateway) KeyID() string { return "test-key" }
func (g *testGateway) CreateOrder(_ context.Context, amount int64, receipt string) (string, error) {
	if amount != 200 || receipt != "reg" {
		return "", errors.New("wrong amount or receipt")
	}
	g.creations++
	return "order_123", nil
}
func (*testGateway) VerifyCheckout(orderID string, proof razorpay.Proof) bool {
	return orderID == proof.OrderID && proof.Signature == "valid"
}
func (g *testGateway) Captured(_ context.Context, order, payment string, amount int64) error {
	if order != "order_123" || payment != "pay_123" || amount != 200 {
		return razorpay.ErrPaymentMismatch
	}
	if !g.captured {
		return razorpay.ErrNotCaptured
	}
	return nil
}
