// These tests exercise both ₹2 checkouts (performer registration and seat
// booking) through the real HTTP handlers and PostgreSQL, with a local
// Razorpay transport standing in for the merchant. They never send a request
// to Razorpay or create a remote order.
//
// Each test migrates an isolated schema in the disposable database named by
// STAGEX_TEST_POSTGRES_URL and drops it afterwards.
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
	"sync"
	"testing"
	"time"

	"github.com/iig/stagex/backend/internal/coupons"
	"github.com/iig/stagex/backend/internal/myevents"
	"github.com/iig/stagex/backend/internal/payments"
	"github.com/iig/stagex/backend/internal/platform/auth"
	"github.com/iig/stagex/backend/internal/platform/database"
	"github.com/iig/stagex/backend/internal/platform/razorpay"
	"github.com/iig/stagex/backend/internal/platform/sales"
	"github.com/iig/stagex/backend/internal/registrations"
	"github.com/iig/stagex/backend/internal/tickets"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	fixtureKeyID     = "rzp_test_contract"
	fixtureKeySecret = "api-fixture"
	fixtureHookKey   = "webhook-fixture"
)

// fixturePayment is what the merchant fixture reports for GET /v1/payments/{id}.
type fixturePayment struct {
	OrderID  string
	Status   string // captured | authorized | failed
	Amount   int64
	Refunded int64
}

// merchantFixture is an in-process Razorpay. Orders are numbered order_f1,
// order_f2, … in creation order. A payment pay_fN defaults to a full ₹2 capture
// of order_fN; tests override that through payments.
type merchantFixture struct {
	mu       sync.Mutex
	orders   int
	payments map[string]fixturePayment
}

func (f *merchantFixture) setPayment(id string, p fixturePayment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.payments == nil {
		f.payments = map[string]fixturePayment{}
	}
	f.payments[id] = p
}

func (f *merchantFixture) orderCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.orders
}

func (f *merchantFixture) RoundTrip(r *http.Request) (*http.Response, error) {
	id, secret, ok := r.BasicAuth()
	if !ok || id != fixtureKeyID || secret != fixtureKeySecret || r.URL.Host != "api.razorpay.com" {
		return nil, fmt.Errorf("unexpected merchant")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var body string
	switch {
	case r.Method == "POST" && r.URL.Path == "/v1/orders":
		var order struct {
			Amount   int
			Currency string
		}
		if err := json.NewDecoder(r.Body).Decode(&order); err != nil || order.Amount != 200 || order.Currency != "INR" {
			return nil, fmt.Errorf("unexpected order amount: %v", order)
		}
		f.orders++
		body = fmt.Sprintf(`{"id":"order_f%d","amount":200,"currency":"INR"}`, f.orders)
	case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/v1/payments/pay_"):
		payment := strings.TrimPrefix(r.URL.Path, "/v1/payments/")
		p, ok := f.payments[payment]
		if !ok {
			p = fixturePayment{OrderID: strings.Replace(payment, "pay_", "order_", 1), Status: "captured", Amount: 200}
		}
		body = fmt.Sprintf(`{"id":%q,"order_id":%q,"status":%q,"captured":%t,"amount":%d,"amount_refunded":%d,"currency":"INR"}`,
			payment, p.OrderID, p.Status, p.Status == "captured", p.Amount, p.Refunded)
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

type fields = map[string]any

// checkoutHarness is one isolated schema with both purchase journeys mounted
// on a mux exactly as cmd/server wires them.
type checkoutHarness struct {
	t         *testing.T
	ctx       context.Context
	db        *pgxpool.Pool
	mux       *http.ServeMux
	merchant  *merchantFixture
	tokens    *auth.Manager
	regSvc    *payments.Service
	ticketSvc *tickets.Service
	draftSvc  *registrations.Service

	family, token                   string
	person, event, category, seat   string
	rivalFamily, rivalToken, rivalP string
}

func newCheckoutHarness(t *testing.T) *checkoutHarness {
	t.Helper()
	url := os.Getenv("STAGEX_TEST_POSTGRES_URL")
	if url == "" {
		t.Skip("set STAGEX_TEST_POSTGRES_URL to run PostgreSQL checkout tests")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(admin.Close)
	schema := fmt.Sprintf("checkout_http_%d", time.Now().UnixNano())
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
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	if err = database.Migrate(ctx, db); err != nil {
		t.Fatal(err)
	}

	h := &checkoutHarness{t: t, ctx: ctx, db: db, mux: http.NewServeMux(), merchant: &merchantFixture{}}
	h.scan(&h.family, `INSERT INTO families(phone) VALUES ('9999900010') RETURNING id`)
	h.scan(&h.person, `INSERT INTO people(family_id,name,dob,gender) VALUES($1,'Fixture',current_date-interval '10 years','other') RETURNING id`, h.family)
	h.scan(&h.rivalFamily, `INSERT INTO families(phone) VALUES ('9999900011') RETURNING id`)
	h.scan(&h.rivalP, `INSERT INTO people(family_id,name,dob,gender) VALUES($1,'Rival',current_date-interval '10 years','other') RETURNING id`, h.rivalFamily)
	h.scan(&h.event, `SELECT id FROM events WHERE name='Nritya Mahotsav'`)
	// Keep the event in the future whatever day the suite runs.
	h.exec(`UPDATE events SET start_date=current_date+10, end_date=current_date+11 WHERE id=$1`, h.event)
	h.scan(&h.category, `UPDATE event_categories SET fee=2 WHERE event_id=$1 AND age_band_id IN (SELECT id FROM admin_age_bands WHERE code='9-12') RETURNING id`, h.event)
	h.scan(&h.seat, `UPDATE admin_hall_seats SET price=2 WHERE id=(SELECT s.id FROM admin_hall_seats s JOIN admin_hall_seat_maps m ON m.id=s.seat_map_id JOIN events e ON e.hall_id=m.hall_id WHERE e.id=$1 AND s.seat_label='A1' LIMIT 1) RETURNING id`, h.event)

	h.tokens = auth.NewManager("jwt-fixture", time.Hour)
	if h.token, err = h.tokens.Issue(h.family, "9999900010"); err != nil {
		t.Fatal(err)
	}
	if h.rivalToken, err = h.tokens.Issue(h.rivalFamily, "9999900011"); err != nil {
		t.Fatal(err)
	}
	coupon := coupons.NewService(coupons.NewPgRepository(db))
	gateway := razorpay.NewClient(fixtureKeyID, fixtureKeySecret, &http.Client{Transport: h.merchant})
	h.regSvc = payments.NewService(payments.NewPgRepository(db), payments.MockProvider{})
	h.ticketSvc = tickets.NewService(tickets.NewRepository(db), couponAdapter{coupon}, 15*time.Minute, 5*time.Minute)
	h.draftSvc = registrations.NewService(registrations.NewPgRepository(db), coupon)
	h.regSvc.UseRazorpay(gateway)
	h.ticketSvc.UseRazorpay(gateway)
	h.setCollections(true)
	registrations.RegisterRoutes(h.mux, registrations.NewController(h.draftSvc), h.tokens.Middleware)
	payments.RegisterRoutes(h.mux, payments.NewController(h.regSvc), h.tokens.Middleware)
	tickets.RegisterRoutes(h.mux, tickets.NewController(h.ticketSvc), h.tokens.Middleware)
	myevents.RegisterRoutes(h.mux, myevents.NewController(myevents.NewService(db)), h.tokens.Middleware)
	h.mux.Handle("POST /api/payments/webhook", razorpay.Webhook(fixtureHookKey, h.regSvc.SettleWebhook, h.ticketSvc.SettleWebhook))
	return h
}

// setCollections flips the server-side sales switch for all three services,
// as a restart with a different PAYMENT_COLLECTIONS would.
func (h *checkoutHarness) setCollections(open bool) {
	gate := sales.NewGate(open, "test")
	h.draftSvc.UseSales(gate)
	h.regSvc.UseSales(gate)
	h.ticketSvc.UseSales(gate)
}

func (h *checkoutHarness) scan(out *string, q string, args ...any) {
	h.t.Helper()
	if err := h.db.QueryRow(h.ctx, q, args...).Scan(out); err != nil {
		h.t.Fatal(err)
	}
}

func (h *checkoutHarness) exec(q string, args ...any) {
	h.t.Helper()
	if _, err := h.db.Exec(h.ctx, q, args...); err != nil {
		h.t.Fatal(err)
	}
}

func (h *checkoutHarness) count(q string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.db.QueryRow(h.ctx, q, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// serve sends one request through the mux. It never calls t.Fatal, so it is
// safe from the goroutines of a race test.
func (h *checkoutHarness) serve(method, path, token string, body any) *httptest.ResponseRecorder {
	var reader io.Reader = http.NoBody
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
		reader = bytes.NewReader(raw)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	if path == "/api/payments/webhook" {
		req.Header.Set("X-Razorpay-Signature", fixtureSignature(fixtureHookKey, raw))
	} else if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.mux.ServeHTTP(w, req)
	return w
}

// status returns only the HTTP code (goroutine-safe).
func (h *checkoutHarness) status(method, path, token string, body any) int {
	return h.serve(method, path, token, body).Code
}

// list decodes a response whose data is an array.
func (h *checkoutHarness) list(path, token string) []map[string]any {
	h.t.Helper()
	w := h.serve("GET", path, token, nil)
	var env struct{ Data []map[string]any }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &env) != nil {
		h.t.Fatalf("GET %s: HTTP %d: %s", path, w.Code, w.Body.String())
	}
	return env.Data
}

// call sends one request and returns the decoded data envelope (or the error
// body's code for a failure).
func (h *checkoutHarness) call(method, path, token string, body any, want int) fields {
	h.t.Helper()
	w := h.serve(method, path, token, body)
	if w.Code != want {
		h.t.Fatalf("%s %s: HTTP %d, wanted %d: %s", method, path, w.Code, want, w.Body.String())
	}
	if w.Body.Len() == 0 {
		return nil
	}
	var env struct {
		Data  map[string]any
		Error struct{ Code string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &env); err != nil {
		return nil // plain-text webhook acknowledgement
	}
	if w.Code >= 400 {
		return fields{"code": env.Error.Code}
	}
	return env.Data
}

func (h *checkoutHarness) post(path string, body any, want int) fields {
	h.t.Helper()
	return h.call("POST", path, h.token, body, want)
}

func (h *checkoutHarness) webhook(event, orderID, paymentID string, want int) {
	h.t.Helper()
	h.call("POST", "/api/payments/webhook", "", fields{"event": event, "payload": fields{"payment": fields{"entity": fields{"id": paymentID, "order_id": orderID}}}}, want)
}

func (h *checkoutHarness) captured(orderID, paymentID string) {
	h.t.Helper()
	h.webhook("payment.captured", orderID, paymentID, 200)
}

func (h *checkoutHarness) proof(orderID, paymentID string) fields {
	return fields{"razorpayOrderId": orderID, "razorpayPaymentId": paymentID,
		"razorpaySignature": fixtureSignature(fixtureKeySecret, []byte(orderID+"|"+paymentID))}
}

// newRegistration creates a pending ₹2 registration and opens its order.
func (h *checkoutHarness) newRegistration() (regID, orderID string) {
	h.t.Helper()
	reg := h.post("/api/registrations", fields{"eventId": h.event, "entries": []fields{{"personId": h.person, "eventCategoryId": h.category}}}, 201)
	order := h.post("/api/payments/order", fields{"registrationId": reg["id"]}, 201)
	if order["provider"] != "razorpay" || order["amountPaise"] != float64(200) {
		h.t.Fatalf("unexpected registration order %v", order)
	}
	return reg["id"].(string), order["orderRef"].(string)
}

func (h *checkoutHarness) verifyRegistration(regID, orderID, paymentID string, want int) fields {
	h.t.Helper()
	body := h.proof(orderID, paymentID)
	body["registrationId"] = regID
	return h.post("/api/payments/verify", body, want)
}

// newBooking holds seat A1 for the family and opens its order.
func (h *checkoutHarness) newBooking() (bookingID, orderID string) {
	h.t.Helper()
	hold := h.post("/api/tickets/hold", fields{"eventId": h.event, "seatIds": []string{h.seat}}, 201)
	booking := h.post("/api/tickets/bookings", fields{"holdGroupId": hold["holdGroupId"]}, 201)
	intent := h.post("/api/tickets/bookings/"+booking["id"].(string)+"/pay", fields{}, 201)
	if intent["provider"] != "razorpay" || intent["amountPaise"] != float64(200) {
		h.t.Fatalf("unexpected booking order %v", intent)
	}
	return booking["id"].(string), intent["providerRef"].(string)
}

func (h *checkoutHarness) confirmBooking(bookingID, orderID, paymentID string, want int) fields {
	h.t.Helper()
	return h.post("/api/tickets/bookings/"+bookingID+"/confirm", h.proof(orderID, paymentID), want)
}

func (h *checkoutHarness) regStatus(regID string) string {
	h.t.Helper()
	var s string
	h.scan(&s, `SELECT status FROM registrations WHERE id=$1`, regID)
	return s
}

func (h *checkoutHarness) bookingStatus(bookingID string) string {
	h.t.Helper()
	var s string
	h.scan(&s, `SELECT status FROM bookings WHERE id=$1`, bookingID)
	return s
}

func (h *checkoutHarness) seatsSold(bookingID string) int {
	return h.count(`SELECT count(*) FROM event_seat_status WHERE booking_id=$1 AND status='booked'`, bookingID)
}

func (h *checkoutHarness) exceptions() int {
	return h.count(`SELECT count(*) FROM payment_exceptions`)
}

// The original two-flow acceptance path, preserved: one merchant, ₹2 each,
// registration settled by the signed browser callback and the seat by webhook
// alone (as if the buyer closed the tab), with duplicate deliveries.
func TestBothCheckoutRoutesUseOneMerchant(t *testing.T) {
	h := newCheckoutHarness(t)
	reg := h.post("/api/registrations", fields{"eventId": h.event, "entries": []fields{{"personId": h.person, "eventCategoryId": h.category}}}, 201)
	requestOrder := fields{"registrationId": reg["id"]}
	first := h.post("/api/payments/order", requestOrder, 201)
	repeat := h.post("/api/payments/order", requestOrder, 201)
	hold := h.post("/api/tickets/hold", fields{"eventId": h.event, "seatIds": []string{h.seat}}, 201)
	booking := h.post("/api/tickets/bookings", fields{"holdGroupId": hold["holdGroupId"]}, 201)
	payPath := "/api/tickets/bookings/" + booking["id"].(string)
	second := h.post(payPath+"/pay", fields{}, 201)
	if h.merchant.orderCount() != 2 || first["orderRef"] != repeat["orderRef"] || first["keyId"] != second["keyId"] || first["amountPaise"] != float64(200) || second["amountPaise"] != float64(200) {
		t.Fatal(first, second, repeat)
	}
	h.post("/api/payments/confirm", fields{"registrationId": reg["id"], "success": true}, 403)
	if result := h.verifyRegistration(reg["id"].(string), first["orderRef"].(string), "pay_f1", 200); result["status"] != "paid" {
		t.Fatal(result)
	}
	for _, id := range []string{"2", "1", "2"} {
		h.captured("order_f"+id, "pay_f"+id)
	}
	sold := h.seatsSold(booking["id"].(string))
	paid := h.count(`SELECT count(*) FROM payments WHERE registration_id=$1 AND status='success' AND payment_id='pay_f1'`, reg["id"])
	if sold != 1 || paid != 1 || h.exceptions() != 0 {
		t.Fatal(sold, paid, h.exceptions())
	}
}

// Reproduction: a second captured payment against a registration that is
// already paid. Razorpay keeps retrying a non-2xx webhook for 24 hours and
// then disables it, and nothing records the money owed back.
func TestRegistrationSecondCaptureFilesOneException(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, orderID := h.newRegistration()
	h.verifyRegistration(regID, orderID, "pay_f1", 200)
	h.merchant.setPayment("pay_dup", fixturePayment{OrderID: orderID, Status: "captured", Amount: 200})
	h.captured(orderID, "pay_dup")
	h.captured(orderID, "pay_dup") // redelivery
	if h.regStatus(regID) != "paid" || h.exceptions() != 1 {
		t.Fatalf("status %s, exceptions %d", h.regStatus(regID), h.exceptions())
	}
	var kind, purchase, order, payment, reason string
	var amount float64
	if err := h.db.QueryRow(h.ctx, `SELECT purchase_kind,purchase_id::text,order_ref,payment_id,amount,reason FROM payment_exceptions`).
		Scan(&kind, &purchase, &order, &payment, &amount, &reason); err != nil {
		t.Fatal(err)
	}
	if kind != "registration" || purchase != regID || order != orderID || payment != "pay_dup" || amount != 2 || reason == "" {
		t.Fatal(kind, purchase, order, payment, amount, reason)
	}
}

// Reproduction: money captured for a registration that was cancelled before
// the capture landed.
func TestRegistrationCaptureAfterCancellationFilesException(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, orderID := h.newRegistration()
	h.exec(`UPDATE registrations SET status='cancelled' WHERE id=$1`, regID)
	h.captured(orderID, "pay_f1")
	h.captured(orderID, "pay_f1")
	if h.regStatus(regID) != "cancelled" || h.exceptions() != 1 {
		t.Fatalf("status %s, exceptions %d", h.regStatus(regID), h.exceptions())
	}
	// The buyer's own callback reports the same outcome without a second record.
	if res := h.verifyRegistration(regID, orderID, "pay_f1", 409); res["code"] != "refund_due" {
		t.Fatal(res)
	}
	if h.exceptions() != 1 {
		t.Fatal(h.exceptions())
	}
}

// Reproduction: a second captured payment against a confirmed seat booking.
func TestBookingSecondCaptureFilesOneException(t *testing.T) {
	h := newCheckoutHarness(t)
	bookingID, orderID := h.newBooking()
	h.confirmBooking(bookingID, orderID, "pay_f1", 200)
	h.merchant.setPayment("pay_dup", fixturePayment{OrderID: orderID, Status: "captured", Amount: 200})
	h.captured(orderID, "pay_dup")
	h.captured(orderID, "pay_dup")
	if h.bookingStatus(bookingID) != "confirmed" || h.seatsSold(bookingID) != 1 || h.exceptions() != 1 {
		t.Fatalf("status %s, sold %d, exceptions %d", h.bookingStatus(bookingID), h.seatsSold(bookingID), h.exceptions())
	}
}

// Reproduction: the late capture after a seat was resold already cancels the
// booking with a refund due; it must also be findable by gateway reference.
func TestBookingLateCaptureAfterResaleIsTraceable(t *testing.T) {
	h := newCheckoutHarness(t)
	bookingID, orderID := h.newBooking()
	// The hold lapses past grace and a rival buys the seat.
	h.exec(`UPDATE bookings SET hold_expires_at=now()-interval '1 hour' WHERE id=$1`, bookingID)
	h.exec(`UPDATE event_seat_status SET hold_expires_at=now()-interval '1 hour' WHERE event_id=$1 AND seat_id=$2`, h.event, h.seat)
	rivalHold := h.call("POST", "/api/tickets/hold", h.rivalToken, fields{"eventId": h.event, "seatIds": []string{h.seat}}, 201)
	h.captured(orderID, "pay_f1")
	h.captured(orderID, "pay_f1")
	if h.bookingStatus(bookingID) != "cancelled" || h.seatsSold(bookingID) != 0 || h.exceptions() != 1 {
		t.Fatalf("status %s, sold %d, exceptions %d", h.bookingStatus(bookingID), h.seatsSold(bookingID), h.exceptions())
	}
	held := h.count(`SELECT count(*) FROM event_seat_status WHERE seat_id=$1 AND hold_group_id=$2 AND status='held'`, h.seat, rivalHold["holdGroupId"])
	if held != 1 {
		t.Fatal("rival lost the resold seat")
	}
}

// Reproduction: the browser callback can arrive while the payment is only
// authorized. That is a pending state, not a server error.
func TestAuthorizedButUncapturedPaymentIsPending(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, regOrder := h.newRegistration()
	bookingID, bookingOrder := h.newBooking()
	h.merchant.setPayment("pay_f1", fixturePayment{OrderID: regOrder, Status: "authorized", Amount: 200})
	h.merchant.setPayment("pay_f2", fixturePayment{OrderID: bookingOrder, Status: "authorized", Amount: 200})
	if res := h.verifyRegistration(regID, regOrder, "pay_f1", 409); res["code"] != "payment_pending" {
		t.Fatal(res)
	}
	if res := h.confirmBooking(bookingID, bookingOrder, "pay_f2", 409); res["code"] != "payment_pending" {
		t.Fatal(res)
	}
	if h.regStatus(regID) != "pending" || h.bookingStatus(bookingID) != "payment_processing" {
		t.Fatal(h.regStatus(regID), h.bookingStatus(bookingID))
	}
	// Capture lands; the webhook completes both exactly once.
	h.merchant.setPayment("pay_f1", fixturePayment{OrderID: regOrder, Status: "captured", Amount: 200})
	h.merchant.setPayment("pay_f2", fixturePayment{OrderID: bookingOrder, Status: "captured", Amount: 200})
	h.captured(regOrder, "pay_f1")
	h.captured(bookingOrder, "pay_f2")
	if h.regStatus(regID) != "paid" || h.bookingStatus(bookingID) != "confirmed" || h.seatsSold(bookingID) != 1 || h.exceptions() != 0 {
		t.Fatal(h.regStatus(regID), h.bookingStatus(bookingID))
	}
}

func (h *checkoutHarness) entries(regID string) int {
	return h.count(`SELECT count(*) FROM entries WHERE registration_id=$1`, regID)
}

// Registration: a failed attempt changes nothing, the retry reuses the one
// order, the buyer's browser is lost after paying and the webhook alone
// completes it; replays and redeliveries fulfil once; another family cannot
// settle it; forged signatures are refused.
func TestRegistrationCheckoutLifecycle(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, orderID := h.newRegistration()
	h.merchant.setPayment("pay_failed", fixturePayment{OrderID: orderID, Status: "failed", Amount: 200})
	h.webhook("payment.failed", orderID, "pay_failed", 200)
	if retry := h.post("/api/payments/order", fields{"registrationId": regID}, 201); retry["orderRef"] != orderID || h.merchant.orderCount() != 1 {
		t.Fatalf("retry opened another order: %v", retry)
	}
	bad := h.proof(orderID, "pay_f1")
	bad["registrationId"], bad["razorpaySignature"] = regID, strings.Repeat("0", 64)
	h.post("/api/payments/verify", bad, 400)
	rival := h.proof(orderID, "pay_f1")
	rival["registrationId"] = regID
	h.call("POST", "/api/payments/verify", h.rivalToken, rival, 404)
	if h.regStatus(regID) != "pending" {
		t.Fatal(h.regStatus(regID))
	}
	h.captured(orderID, "pay_f1") // browser lost; webhook only
	h.captured(orderID, "pay_f1")
	if res := h.verifyRegistration(regID, orderID, "pay_f1", 200); res["status"] != "paid" {
		t.Fatal(res)
	}
	paid := h.count(`SELECT count(*) FROM payments WHERE registration_id=$1 AND status='success'`, regID)
	if h.regStatus(regID) != "paid" || paid != 1 || h.entries(regID) != 1 || h.exceptions() != 0 {
		t.Fatalf("status %s paid %d entries %d exceptions %d", h.regStatus(regID), paid, h.entries(regID), h.exceptions())
	}
	h.post("/api/payments/order", fields{"registrationId": regID}, 409)
}

// Booking: the same lifecycle for a seat.
func TestBookingCheckoutLifecycle(t *testing.T) {
	h := newCheckoutHarness(t)
	bookingID, orderID := h.newBooking()
	h.merchant.setPayment("pay_failed", fixturePayment{OrderID: orderID, Status: "failed", Amount: 200})
	h.webhook("payment.failed", orderID, "pay_failed", 200)
	if retry := h.post("/api/tickets/bookings/"+bookingID+"/pay", fields{}, 201); retry["providerRef"] != orderID || h.merchant.orderCount() != 1 {
		t.Fatalf("retry opened another order: %v", retry)
	}
	bad := h.proof(orderID, "pay_f1")
	bad["razorpaySignature"] = strings.Repeat("0", 64)
	h.post("/api/tickets/bookings/"+bookingID+"/confirm", bad, 400)
	h.call("POST", "/api/tickets/bookings/"+bookingID+"/confirm", h.rivalToken, h.proof(orderID, "pay_f1"), 404)
	if h.bookingStatus(bookingID) != "payment_processing" || h.seatsSold(bookingID) != 0 {
		t.Fatal(h.bookingStatus(bookingID))
	}
	if res := h.confirmBooking(bookingID, orderID, "pay_f1", 200); res["outcome"] != "confirmed" {
		t.Fatal(res)
	}
	if res := h.confirmBooking(bookingID, orderID, "pay_f1", 200); res["outcome"] != "already_confirmed" {
		t.Fatal(res)
	}
	h.captured(orderID, "pay_f1")
	h.captured(orderID, "pay_f1")
	succeeded := h.count(`SELECT count(*) FROM booking_payments WHERE booking_id=$1 AND status='succeeded'`, bookingID)
	if h.bookingStatus(bookingID) != "confirmed" || h.seatsSold(bookingID) != 1 || succeeded != 1 || h.exceptions() != 0 {
		t.Fatalf("status %s sold %d succeeded %d exceptions %d", h.bookingStatus(bookingID), h.seatsSold(bookingID), succeeded, h.exceptions())
	}
}

// Closing collections stops every new purchase but completes those already
// in flight, and review pricing stays available without acquiring anything.
func TestClosedCollectionsBlockNewPurchasesButSettleInFlight(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, regOrder := h.newRegistration()
	bookingID, bookingOrder := h.newBooking()
	h.setCollections(false)

	if st := h.call("GET", "/api/payments/status", "", nil, 200); st["collections"] != "closed" || st["mode"] != "test" || st["message"] == "" {
		t.Fatal(st)
	}
	regsBefore := h.count(`SELECT count(*) FROM registrations`)
	for _, c := range []struct {
		path string
		body any
	}{
		{"/api/registrations", fields{"eventId": h.event, "entries": []fields{{"personId": h.person, "eventCategoryId": h.category}}}},
		{"/api/payments/order", fields{"registrationId": regID}},
		{"/api/tickets/hold", fields{"eventId": h.event, "seatIds": []string{h.seat}}},
		{"/api/tickets/bookings/" + bookingID + "/pay", fields{}},
	} {
		if res := h.post(c.path, c.body, 403); res["code"] != "sales_closed" {
			t.Fatalf("%s: %v", c.path, res)
		}
	}

	// Review pricing: server totals, nothing persisted or held.
	q := h.call("POST", "/api/registrations/quote", h.rivalToken, fields{"eventId": h.event, "entries": []fields{{"personId": h.rivalP, "eventCategoryId": h.category}}}, 200)
	if q["total"] != float64(2) || q["id"] != "" {
		t.Fatal(q)
	}
	sq := h.call("POST", "/api/tickets/quote", h.rivalToken, fields{"eventId": h.event, "seatIds": []string{h.seat}}, 200)
	if totals, _ := sq["totals"].(map[string]any); totals == nil || totals["total"] != float64(2) {
		t.Fatal(sq)
	}
	if h.count(`SELECT count(*) FROM registrations`) != regsBefore ||
		h.count(`SELECT count(*) FROM event_seat_status WHERE held_by=$1`, h.rivalFamily) != 0 {
		t.Fatal("a quote acquired inventory")
	}

	// In-flight purchases still complete: browser callback and webhook.
	h.verifyRegistration(regID, regOrder, "pay_f1", 200)
	h.captured(bookingOrder, "pay_f2")
	if h.regStatus(regID) != "paid" || h.bookingStatus(bookingID) != "confirmed" || h.seatsSold(bookingID) != 1 || h.exceptions() != 0 {
		t.Fatal(h.regStatus(regID), h.bookingStatus(bookingID))
	}
}
