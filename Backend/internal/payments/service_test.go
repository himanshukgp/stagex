package payments

import (
	"context"
	"errors"
	"testing"
	"time"
)

// fakeRepo is an in-memory payments store for tests.
type fakeRepo struct {
	payment  *paymentRecord
	reg      *regInfo
	attempts int
	status   string
}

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
func (f *fakeRepo) SetRegistrationStatus(_ context.Context, status string, _ *time.Time) error {
	f.status = status
	f.reg.Status = status
	return nil
}

func TestCreateOrderIncrementsAttempt(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: 0}
	svc := NewService(repo, MockProvider{})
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
	svc := NewService(repo, MockProvider{})
	if _, err := svc.CreateOrder(context.Background(), "fam", "reg"); err == nil {
		t.Fatal("expected lockout after max attempts")
	}
}

func TestConfirmSuccessMarksPaid(t *testing.T) {
	repo := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: 1}
	svc := NewService(repo, MockProvider{})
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
	svc := NewService(repo, MockProvider{})
	res, _ := svc.Confirm(context.Background(), "fam", "reg", false)
	if res.Status != "failed" || res.AttemptsLeft != maxAttempts-1 {
		t.Fatalf("unexpected fail result: %+v", res)
	}
	if repo.status != "held" {
		t.Fatalf("expected entries held, got %s", repo.status)
	}

	// At the cap → locked.
	repo2 := &fakeRepo{reg: &regInfo{Total: 499, Status: "pending"}, attempts: maxAttempts}
	svc2 := NewService(repo2, MockProvider{})
	res2, _ := svc2.Confirm(context.Background(), "fam", "reg", false)
	if res2.Status != "locked" || res2.AttemptsLeft != 0 {
		t.Fatalf("expected locked, got %+v", res2)
	}
}
