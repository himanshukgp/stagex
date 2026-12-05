// This test exercises both ₹2 checkouts with PostgreSQL and a local Razorpay
// transport. It never sends a request to a merchant or creates a remote order.
package main

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/coupons"
	"github.com/iig/stagex/backend/internal/payments"
	"github.com/iig/stagex/backend/internal/platform/auth"
	"github.com/iig/stagex/backend/internal/platform/database"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"github.com/iig/stagex/backend/internal/registrations"
	"github.com/iig/stagex/backend/internal/tickets"
	"github.com/jackc/pgx/v5/pgxpool"
)

type merchantFixture struct{ orders int }

func (f *merchantFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	const key = "rzp_test_contract"
	id, secret, ok := r.BasicAuth()
	if !ok || id != key || secret != "api-fixture" || r.URL.Host != "api.razorpay.com" {
		return nil, fmt.Errorf("unexpected merchant")
	}
	var body string
	switch r.Method + " " + r.URL.Path {
	case "POST /v1/orders":
		var order struct {
			Amount   int
			Currency string
		}
		if err := json.NewDecoder(r.Body).Decode(&order); err != nil || order.Amount != 200 || order.Currency != "INR" {
			return nil, fmt.Errorf("unexpected order amount: %v", order)
		}
		f.orders++
		body = fmt.Sprintf(`{"id":"order_f%d","amount":200,"currency":"INR"}`, f.orders)
	case "GET /v1/payments/pay_f1", "GET /v1/payments/pay_f2":
		payment := strings.TrimPrefix(r.URL.Path, "/v1/payments/")
		body = fmt.Sprintf(`{"id":%q,"order_id":%q,"status":"captured","captured":true,"amount":200,"currency":"INR"}`, payment, strings.Replace(payment, "pay_", "order_", 1))
	default:
		return nil, fmt.Errorf("unexpected Razorpay request %s %s", r.Method, r.URL.Path)
	}
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
}
func fixtureSignature(secret string, raw []byte) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))
}

func TestBothCheckoutRoutesUseOneMerchant(t *testing.T) {
	url := os.Getenv("STAGEX_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("set STAGEX_TEST_POSTGRES_URL to run PostgreSQL checkout tests")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	schema := fmt.Sprintf("checkout_http_%d", time.Now().UnixNano())
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if err = database.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}
	var family, person, event, category, seat string
	query := func(out *string, q string, args ...any) {
		t.Helper()
		if err := db.QueryRow(ctx, q, args...).Scan(out); err != nil {
			t.Fatal(err)
		}
	}
	query(&family, `INSERT INTO families(phone) VALUES ('9999900010') RETURNING id`)
	query(&person, `INSERT INTO people(family_id,name,dob,gender) VALUES($1,'Fixture',current_date-interval '10 years','other') RETURNING id`, family)
	query(&event, `SELECT id FROM events WHERE name='Nritya Mahotsav'`)
	query(&category, `UPDATE event_categories SET fee=2 WHERE event_id=$1 AND age_band_id IN (SELECT id FROM admin_age_bands WHERE code='9-12') RETURNING id`, event)
	query(&seat, `UPDATE admin_hall_seats SET price=2 WHERE id=(SELECT s.id FROM admin_hall_seats s JOIN admin_hall_seat_maps m ON m.id=s.seat_map_id JOIN events e ON e.hall_id=m.hall_id WHERE e.id=$1 AND s.seat_label='A1' LIMIT 1) RETURNING id`, event)

	mux := http.NewServeMux()
	tokens := auth.NewManager("jwt-fixture", time.Hour)
	token, err := tokens.Issue(family, "9999900010")
	if err != nil {
		t.Fatal(err)
	}
	coupon := coupons.NewService(coupons.NewPgRepository(db))
	registrations.RegisterRoutes(mux, registrations.NewController(registrations.NewService(registrations.NewPgRepository(db), coupon)), tokens.Middleware)
	merchant := &merchantFixture{}
	gateway := razorpay.NewClient("rzp_test_contract", "api-fixture", &http.Client{Transport: merchant})
	regSvc := payments.NewService(payments.NewPgRepository(db), payments.MockProvider{})
	ticketSvc := tickets.NewService(tickets.NewRepository(db), couponAdapter{coupon}, 15*time.Minute, 5*time.Minute)
	regSvc.UseRazorpay(gateway)
	ticketSvc.UseRazorpay(gateway)
	payments.RegisterRoutes(mux, payments.NewController(regSvc), tokens.Middleware)
	tickets.RegisterRoutes(mux, tickets.NewController(ticketSvc), tokens.Middleware)
	mux.Handle("POST /api/payments/webhook", razorpay.Webhook("webhook-fixture", regSvc.SettleWebhook, ticketSvc.SettleWebhook))
	post := func(path string, body any, want int) map[string]any {
		t.Helper()
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		if path == "/api/payments/webhook" {
			req.Header.Set("X-Razorpay-Signature", fixtureSignature("webhook-fixture", raw))
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: HTTP %d, wanted %d: %s", path, w.Code, want, w.Body.String())
		}
		if w.Body.Len() == 0 || w.Code >= 400 {
			return nil
		}
		var env struct{ Data map[string]any }
		if err = json.Unmarshal(w.Body.Bytes(), &env); err != nil {
			t.Fatal(err)
		}
		return env.Data
	}
	type fields = map[string]any
	reg := post("/api/registrations", fields{"eventId": event, "entries": []fields{{"personId": person, "eventCategoryId": category}}}, 201)
	requestOrder := fields{"registrationId": reg["id"]}
	first := post("/api/payments/order", requestOrder, 201)
	repeat := post("/api/payments/order", requestOrder, 201)
	hold := post("/api/tickets/hold", fields{"eventId": event, "seatIds": []string{seat}}, 201)
	booking := post("/api/tickets/bookings", fields{"holdGroupId": hold["holdGroupId"]}, 201)
	payPath := "/api/tickets/bookings/" + booking["id"].(string)
	second := post(payPath+"/pay", fields{}, 201)
	if merchant.orders != 2 || first["orderRef"] != repeat["orderRef"] || first["keyId"] != second["keyId"] || first["amountPaise"] != float64(200) || second["amountPaise"] != float64(200) {
		t.Fatal(first, second, repeat)
	}
	// Confirm registration via Checkout. Deliver seat capture via webhook only,
	// as if the buyer closed the tab before StageX received the browser callback.
	post("/api/payments/confirm", fields{"registrationId": reg["id"], "success": true}, 403)
	proof := fields{"registrationId": reg["id"], "razorpayOrderId": first["orderRef"], "razorpayPaymentId": "pay_f1", "razorpaySignature": fixtureSignature("api-fixture", []byte("order_f1|pay_f1"))}
	if result := post("/api/payments/verify", proof, 200); result["status"] != "paid" {
		t.Fatal(result)
	}
	for _, id := range []string{"2", "1", "2"} {
		post("/api/payments/webhook", fields{"event": "payment.captured", "payload": fields{"payment": fields{"entity": fields{"id": "pay_f" + id, "order_id": "order_f" + id}}}}, 200)
	}
	var sold, paid int
	if err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM event_seat_status WHERE booking_id=$1 AND status='booked'),(SELECT count(*) FROM payments WHERE registration_id=$2 AND status='success' AND payment_id='pay_f1')`, booking["id"], reg["id"]).Scan(&sold, &paid); err != nil || sold != 1 || paid != 1 {
		t.Fatal(sold, paid, err)
	}
}
