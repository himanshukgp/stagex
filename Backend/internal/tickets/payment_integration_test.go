package tickets

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"

	"os"
	"strings"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/platform/database"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"github.com/iig/stagex/backend/internal/platform/sales"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Each run migrates an isolated schema in the disposable PostgreSQL database.
func seatPaymentFixture(t *testing.T) (*Service, *Booking, string) {
	t.Helper()
	url := os.Getenv("STAGEX_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("set STAGEX_TEST_POSTGRES_URL to a disposable local PostgreSQL database")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	id, err := NewGroupID()
	if err != nil {
		t.Fatal(err)
	}
	schema := "seat_test_" + strings.ReplaceAll(id, "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	})
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	if err = database.Migrate(ctx, pool); err != nil {
		t.Fatal(err)
	}
	var family, event, seat string
	if err = pool.QueryRow(ctx, "INSERT INTO families(phone) VALUES ('9999900001') RETURNING id::text").Scan(&family); err != nil {
		t.Fatal(err)
	}
	if err = pool.QueryRow(ctx, `
		SELECT e.id::text, s.id::text FROM events e JOIN admin_hall_seat_maps m ON m.hall_id=e.hall_id
		JOIN admin_hall_seats s ON s.seat_map_id=m.id WHERE s.seat_label='A1' LIMIT 1`).Scan(&event, &seat); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE events SET start_date=CURRENT_DATE+2 WHERE id=$1", event); err != nil {
		t.Fatal(err)
	}
	if _, err = pool.Exec(ctx, "UPDATE admin_hall_seats SET price=2 WHERE id=$1", seat); err != nil {
		t.Fatal(err)
	}
	s := NewService(NewRepository(pool), nil, 15*time.Minute, time.Minute)
	s.UseSales(sales.NewGate(true, "test"))
	hold, err := s.Hold(ctx, event, family, []string{seat})
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreateBooking(ctx, family, hold.HoldGroupID, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, b, family
}

func TestBookingRequiresItsOwnOrder(t *testing.T) {
	s, b, family := seatPaymentFixture(t)
	ctx := context.Background()
	intent, err := s.StartPayment(ctx, b.ID, family)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Confirm(ctx, b.ID, family, confirmRequest{ProviderRef: intent.ProviderRef + "-other", Success: true}); err == nil {
		t.Fatal("accepted confirmation of an unrelated order")
	}
}

type bookingTransport func(*http.Request) (*http.Response, error)

func (f bookingTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func bookingGateway(s *Service) *atomic.Int64 {
	var orders atomic.Int64
	transport := bookingTransport(func(r *http.Request) (*http.Response, error) {
		var payload string
		switch {
		case r.URL.Path == "/v1/orders":
			var order struct{ Amount int64 }
			if err := json.NewDecoder(r.Body).Decode(&order); err != nil || order.Amount != 200 {
				return nil, fmt.Errorf("invalid order amount %d: %v", order.Amount, err)
			}
			payload = fmt.Sprintf(`{"id":"order_%d","amount":200,"currency":"INR"}`, orders.Add(1))
		case strings.HasPrefix(r.URL.Path, "/v1/payments/pay_"):
			id := strings.TrimPrefix(r.URL.Path, "/v1/payments/")
			payload = fmt.Sprintf(`{"id":%q,"order_id":"order_1","status":"captured","captured":true,"amount":200,"currency":"INR"}`, id)
			if id == "pay_wrong" {
				payload = strings.Replace(payload, `"amount":200`, `"amount":201`, 1)
			}
		default:
			return nil, fmt.Errorf("unexpected gateway path %s", r.URL.Path)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})
	s.UseRazorpay(razorpay.NewClient("fixture", "local-fixture", &http.Client{Transport: transport}))
	return &orders
}

func signedRequest(payment string) confirmRequest {
	h := hmac.New(sha256.New, []byte("local-fixture"))
	h.Write([]byte("order_1|" + payment))
	return confirmRequest{Proof: razorpay.Proof{OrderID: "order_1", PaymentID: payment, Signature: hex.EncodeToString(h.Sum(nil))}}
}

func TestBookingVerifiedCaptureAndReplay(t *testing.T) {
	ctx := context.Background()
	s, b, family := seatPaymentFixture(t)
	orders := bookingGateway(s)
	for i := 0; i < 2; i++ {
		intent, err := s.StartPayment(ctx, b.ID, family)
		if err != nil || intent.Provider != "razorpay" || intent.AmountPaise != 200 || intent.ProviderRef != "order_1" || intent.KeyID != "fixture" {
			t.Fatalf("intent %+v: %v", intent, err)
		}
	}
	if orders.Load() != 1 {
		t.Fatalf("created %d orders", orders.Load())
	}
	for _, req := range []confirmRequest{
		{ProviderRef: "order_1", Success: true},
		{Proof: razorpay.Proof{OrderID: "order_1", PaymentID: "pay_1", Signature: "invalid"}},
		signedRequest("pay_wrong"),
	} {
		if _, err := s.Confirm(ctx, b.ID, family, req); err == nil {
			t.Fatal("accepted unverified capture")
		}
	}
	if _, err := s.Confirm(ctx, b.ID, "00000000-0000-0000-0000-000000000000", signedRequest("pay_1")); err == nil {
		t.Fatal("accepted wrong family")
	}
	result, err := s.Confirm(ctx, b.ID, family, signedRequest("pay_1"))
	if err != nil || result.Outcome != "confirmed" || result.Booking.Status != "confirmed" {
		t.Fatal(result, err)
	}
	if found, err := s.SettleWebhook(ctx, "order_1", "pay_1"); !found || err != nil {
		t.Fatal(found, err)
	}
	if found, err := s.SettleWebhook(ctx, "order_other", "pay_1"); found || err != nil {
		t.Fatal(found, err)
	}
	if _, err := s.Cancel(ctx, b.ID, family, "other", "Changed plans"); err != nil {
		t.Fatal(err)
	}
	result, err = s.Confirm(ctx, b.ID, family, signedRequest("pay_1"))
	if err != nil || result.Outcome != "cancelled_refund_due" || result.Booking.RefundAmount != 2 {
		t.Fatal(result, err)
	}
}

func TestSweptBookingCaptureCreatesOneRefund(t *testing.T) {
	ctx := context.Background()
	s, b, family := seatPaymentFixture(t)
	bookingGateway(s)
	if _, err := s.StartPayment(ctx, b.ID, family); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.repo.SweepExpired(ctx, time.Now().Add(2*time.Hour), time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := s.repo.pool.Exec(ctx, `UPDATE booking_payments SET status='failed' WHERE booking_id=$1`, b.ID); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if found, err := s.SettleWebhook(ctx, "order_1", "pay_1"); !found || err != nil {
			t.Fatal(found, err)
		}
	}
	after, err := s.Booking(ctx, b.ID, family)
	if err != nil || after.Status != "cancelled" || after.RefundStatus != "pending_offline" || after.RefundAmount != 2 {
		t.Fatal(after, err)
	}
	var ref string
	if err = s.repo.pool.QueryRow(ctx, `SELECT payment_id FROM booking_payments WHERE booking_id=$1`, b.ID).Scan(&ref); err != nil || ref != "pay_1" {
		t.Fatal(ref, err)
	}
}

func TestComplimentaryBookingUsesStoredZeroAmount(t *testing.T) {
	ctx := context.Background()
	s, b, family := seatPaymentFixture(t)
	orders := bookingGateway(s)
	if _, err := s.repo.pool.Exec(ctx, `UPDATE bookings SET total=0,discount=subtotal WHERE id=$1`, b.ID); err != nil {
		t.Fatal(err)
	}
	intent, err := s.StartPayment(ctx, b.ID, family)
	if err != nil || intent.Provider != "free" || intent.AmountPaise != 0 || orders.Load() != 0 {
		t.Fatal(intent, err)
	}
	result, err := s.Confirm(ctx, b.ID, family, confirmRequest{ProviderRef: intent.ProviderRef})
	if err != nil || result.Outcome != "confirmed" {
		t.Fatal(result, err)
	}
}

func TestLateCapturePreservesReplacementHold(t *testing.T) {
	ctx := context.Background()
	s, b, family := seatPaymentFixture(t)
	bookingGateway(s)
	if _, err := s.StartPayment(ctx, b.ID, family); err != nil {
		t.Fatal(err)
	}
	var rival string
	if err := s.repo.pool.QueryRow(ctx, "INSERT INTO families(phone) VALUES ('9999900002') RETURNING id").Scan(&rival); err != nil {
		t.Fatal(err)
	}
	seats := []string{b.Items[0].SeatID}
	if _, err := s.Hold(ctx, b.EventID, rival, seats); err == nil {
		t.Fatal("seat was claimed by two families")
	}
	later := time.Now().Add(time.Hour)
	if _, _, err := s.repo.SweepExpired(ctx, later, time.Minute); err != nil {
		t.Fatal(err)
	}
	s.now = func() time.Time { return later }
	hold, err := s.Hold(ctx, b.EventID, rival, seats)
	if err != nil {
		t.Fatal(err)
	}
	if found, err := s.SettleWebhook(ctx, "order_1", "pay_1"); !found || err != nil {
		t.Fatal(found, err)
	}
	var group string
	if err := s.repo.pool.QueryRow(ctx, "SELECT hold_group_id FROM event_seat_status WHERE seat_id=$1 AND held_by=$2 AND status='held'", seats[0], rival).Scan(&group); err != nil || group != hold.HoldGroupID {
		t.Fatal(group, err)
	}
	after, err := s.Booking(ctx, b.ID, family)
	if err != nil || after.Status != "cancelled" || after.RefundAmount != 2 {
		t.Fatal(after, err)
	}
}
