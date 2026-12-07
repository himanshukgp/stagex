package payments

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/platform/sales"
)

// fakeRepo is an in-memory payments store for tests.
type fakeRepo struct {
	payment    *paymentRecord
	reg        *regInfo
	attempts   int
	status     string
	exceptions []string // payment IDs filed as exceptions
	revivable  bool     // what Revive answers for an expired draft
}

func (f *fakeRepo) Revive(context.Context) (bool, error) { return f.revivable, nil }

func (f *fakeRepo) WithRegistration(_ context.Context, regID, familyID string, fn func(*regInfo, ledger) error) error {
	if f.reg == nil || regID != "reg" || familyID != "fam" {
		return errors.New("unknown registration")
	}
	return fn(f.reg, f)
}
func (f *fakeRepo) OwnerByGatewayOrder(_ context.Context, ref string) (string, string, error) {
	if f.payment != nil && f.payment.Provider == "razorpay" && f.payment.OrderRef == ref {
		return "reg", "fam", nil
	}
	return "", "", nil
}
func (f *fakeRepo) AttemptCount(context.Context) (int, error) { return f.attempts, nil }
func (f *fakeRepo) CheckoutOrder(_ context.Context, ref string) (*paymentRecord, error) {
	if p := f.payment; p != nil && p.Provider != "mock" && (p.OrderRef == ref || (ref == "" && p.Status == "created")) {
		return p, nil
	}
	return nil, nil
}
func (f *fakeRepo) Create(_ context.Context, p paymentRecord) error {
	f.payment = &p
	f.attempts++
	return nil
}
func (f *fakeRepo) MarkPaid(_ context.Context, _ paymentRecord, paymentID string) error {
	f.payment.Status = "success"
	f.payment.PaymentID = paymentID
	return nil
}
func (f *fakeRepo) MarkMockPaymentsPaid(context.Context) error { return nil }
func (f *fakeRepo) FileException(_ context.Context, _ paymentRecord, paymentID, _ string) error {
	for _, id := range f.exceptions {
		if id == paymentID {
			return nil
		}
	}
	f.exceptions = append(f.exceptions, paymentID)
	return nil
}
func (f *fakeRepo) SetRegistrationStatus(_ context.Context, status string, _ *time.Time) error {
	f.status = status
	f.reg.Status = status
	return nil
}

func TestCreateOrderIncrementsAttempt(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: 0}
	svc := openService(repo)
	order, err := svc.CreateOrder(context.Background(), "fam", "reg")
	if err != nil {
		t.Fatal(err)
	}
	if order.Attempt != 1 || order.Amount != 499 || order.OrderRef == "" {
		t.Fatalf("unexpected order: %+v", order)
	}
}

func TestCreateOrderLocksAfterMaxAttempts(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: maxAttempts}
	svc := openService(repo)
	if _, err := svc.CreateOrder(context.Background(), "fam", "reg"); err == nil {
		t.Fatal("expected lockout after max attempts")
	}
}

func TestConfirmSuccessMarksPaid(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: 1}
	svc := openService(repo)
	res, err := svc.Confirm(context.Background(), "fam", "reg", true)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "paid" || repo.status != "paid" {
		t.Fatalf("expected paid, got %+v (repo=%s)", res, repo.status)
	}
}

func TestConfirmFailureHoldsAndLocks(t *testing.T) {
	// Below the cap → failed with attempts left.
	repo := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: 1}
	svc := openService(repo)
	res, _ := svc.Confirm(context.Background(), "fam", "reg", false)
	if res.Status != "failed" || res.AttemptsLeft != maxAttempts-1 {
		t.Fatalf("unexpected fail result: %+v", res)
	}
	if repo.status != "held" {
		t.Fatalf("expected entries held, got %s", repo.status)
	}

	// At the cap → locked.
	repo2 := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: maxAttempts}
	svc2 := openService(repo2)
	res2, _ := svc2.Confirm(context.Background(), "fam", "reg", false)
	if res2.Status != "locked" || res2.AttemptsLeft != 0 {
		t.Fatalf("expected locked, got %+v", res2)
	}
}

// openService is a Service with collections open in Razorpay test mode.
func openService(repo Repository) *Service {
	s := NewService(repo, MockProvider{})
	s.UseSales(sales.NewGate(true, "test"))
	return s
}

// Closed is the default: no order is created or handed out and the mock
// cannot confirm, but a captured payment on an existing order still settles.
func TestClosedCollectionsStillSettleOpenOrders(t *testing.T) {
	ctx := context.Background()
	repo := &fakeRepo{reg: &regInfo{Total: 2, Status: "pending"}}
	g := &testGateway{captured: true}
	s := openService(repo)
	s.gateway = g
	order, err := s.CreateOrder(ctx, "fam", "reg")
	if err != nil || order.Mode != "test" || order.KeyID != "test-key" {
		t.Fatalf("open order %+v: %v", order, err)
	}
	s.UseSales(nil)
	for _, call := range []func() error{
		func() error { _, err := s.CreateOrder(ctx, "fam", "reg"); return err },
		func() error {
			mock := NewService(&fakeRepo{reg: &regInfo{Total: 2, Status: "pending"}}, MockProvider{})
			_, err := mock.Confirm(ctx, "fam", "reg", true)
			return err
		},
	} {
		var apiErr *httpx.APIError
		if err := call(); !errors.As(err, &apiErr) || apiErr.Code != "sales_closed" {
			t.Fatalf("closed gate allowed a new collection: %v", err)
		}
	}
	if st := s.SalesStatus(); st.Collections != "closed" || st.Message == "" {
		t.Fatalf("status %+v", st)
	}
	if found, err := s.SettleWebhook(ctx, "order_123", "pay_123"); !found || err != nil || repo.reg.Status != "paid" {
		t.Fatalf("in-flight capture: %v %v %s", found, err, repo.reg.Status)
	}
}
