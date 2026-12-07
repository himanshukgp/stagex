// The client's Cancellation & Refund Policy (migration 013, package
// refundpolicy) on both purchase types, through the real handlers and
// PostgreSQL: the 48-hour window from successful payment, cases the old
// event-day cut-off got wrong, the terms stamped at payment (§9), and the
// window judged on the database clock.
package main

import (
	"strings"
	"testing"
)

const policyVersion = "iig-2026-12-07"

// payFor names the fixture payment that the merchant fixture reports as
// captured against orderID (it maps pay_X to order_X).
func payFor(orderID string) string { return strings.Replace(orderID, "order_", "pay_", 1) }

// paidBooking books seat A1 and settles it (₹2) via the Razorpay fixture.
func (h *checkoutHarness) paidBooking() string {
	h.t.Helper()
	bookingID, orderID := h.newBooking()
	if res := h.confirmBooking(bookingID, orderID, payFor(orderID), 200); h.bookingStatus(bookingID) != "confirmed" {
		h.t.Fatal(res)
	}
	return bookingID
}

func (h *checkoutHarness) cancelBooking(bookingID string, want int) fields {
	h.t.Helper()
	return h.post("/api/my/bookings/"+bookingID+"/cancel", fields{"reason": "change_of_plan"}, want)
}

// Payment stamps the policy in force on both purchase types (§9).
func TestPaymentStampsTheRefundPolicy(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, _ := h.paidRegistration()
	bookingID := h.paidBooking()
	if n := h.count(`SELECT count(*) FROM registrations WHERE id=$1 AND refund_policy=$2 AND refund_window_hours=48
		AND paid_at BETWEEN now()-interval '1 minute' AND now()`, regID, policyVersion); n != 1 {
		t.Fatal("registration not stamped at payment")
	}
	if n := h.count(`SELECT count(*) FROM bookings WHERE id=$1 AND refund_policy=$2 AND refund_window_hours=48
		AND confirmed_at IS NOT NULL`, bookingID, policyVersion); n != 1 {
		t.Fatal("booking not stamped at payment")
	}
	// A draft is not stamped: nothing was paid.
	h.exec(`UPDATE people SET dob=current_date-interval '10 years' WHERE id=$1`, h.rivalP)
	draft := h.draft(h.rivalToken, h.rivalP, 201)
	if n := h.count(`SELECT count(*) FROM registrations WHERE id=$1 AND paid_at IS NULL AND refund_policy IS NULL`, draft["id"]); n != 1 {
		t.Fatal("a draft must not carry payment terms")
	}
}

// The 48-hour boundary, for a registration: just inside is a full refund,
// just outside goes to support, and My Events shows the same deadline.
func TestRegistrationRefundWindowBoundary(t *testing.T) {
	h := newCheckoutHarness(t)
	inside, _ := h.paidRegistration()
	h.exec(`UPDATE registrations SET paid_at = now() - interval '47 hours 59 minutes 30 seconds' WHERE id=$1`, inside)
	row := h.myEvent(inside)
	if row["canCancel"] != true || row["refundDeadline"] == nil {
		t.Fatalf("inside the window: %v", row)
	}
	out := h.cancelReg(h.token, inside, planChange, 200)
	if out["refundStatus"] != "pending_offline" || out["refundAmount"] != float64(2) ||
		!strings.Contains(out["decision"].(string), "within the 48-hour refund window") {
		t.Fatal(out)
	}
	if n := h.count(`SELECT count(*) FROM registrations WHERE id=$1 AND refund_basis='customer_request'
		AND refund_request_channel='self_service' AND refund_requested_at IS NOT NULL AND refund_decision<>''`, inside); n != 1 {
		t.Fatal("decision not recorded")
	}

	h.exec(`UPDATE events SET slots_total=0 WHERE id=$1`, h.event)
	h.exec(`UPDATE people SET dob=current_date-interval '10 years' WHERE id=$1`, h.rivalP)
	rival := h.call("POST", "/api/registrations", h.rivalToken, fields{"eventId": h.event,
		"entries": []fields{{"personId": h.rivalP, "eventCategoryId": h.category}}}, 201)
	rivalOrder := h.call("POST", "/api/payments/order", h.rivalToken, fields{"registrationId": rival["id"]}, 201)
	body := h.proof(rivalOrder["orderRef"].(string), payFor(rivalOrder["orderRef"].(string)))
	body["registrationId"] = rival["id"]
	h.call("POST", "/api/payments/verify", h.rivalToken, body, 200)
	outside := rival["id"].(string)
	h.exec(`UPDATE registrations SET paid_at = now() - interval '48 hours 0 minutes 1 second' WHERE id=$1`, outside)
	res := h.call("POST", "/api/registrations/"+outside+"/cancel", h.rivalToken, planChange, 409)
	if res["code"] != "cannot_cancel" || h.regStatus(outside) != "paid" {
		t.Fatalf("just past 48 hours must be refused and change nothing: %v", res)
	}
}

// The same boundary for a seat booking, with the seat kept until a valid
// cancel and released by it.
func TestBookingRefundWindowBoundary(t *testing.T) {
	h := newCheckoutHarness(t)
	bookingID := h.paidBooking()
	h.exec(`UPDATE bookings SET confirmed_at = now() - interval '48 hours 0 minutes 1 second' WHERE id=$1`, bookingID)
	list := h.list("/api/my/bookings", h.token)
	if len(list) != 1 || list[0]["canCancel"] != false || !strings.Contains(list[0]["cannotCancelWhy"].(string), "48-hour") {
		t.Fatalf("outside the window: %v", list)
	}
	h.cancelBooking(bookingID, 409)
	if h.bookingStatus(bookingID) != "confirmed" || h.seatsSold(bookingID) != 1 {
		t.Fatal("a refused cancel must keep the booking and its seat")
	}

	h.exec(`UPDATE bookings SET confirmed_at = now() - interval '47 hours 59 minutes 30 seconds' WHERE id=$1`, bookingID)
	out := h.cancelBooking(bookingID, 200)
	refund, _ := out["refund"].(map[string]any)
	if h.bookingStatus(bookingID) != "cancelled" || h.seatsSold(bookingID) != 0 || refund["status"] != "pending_offline" || refund["amount"] != float64(2) {
		t.Fatalf("inside the window: %v", out)
	}
	if n := h.count(`SELECT count(*) FROM bookings WHERE id=$1 AND refund_basis='customer_request' AND refund_decision LIKE '%within the 48-hour%'`, bookingID); n != 1 {
		t.Fatal("booking decision not recorded")
	}
}

// Where the old "closes at the start of the event day" rule gave the wrong
// answer, for both purchase types.
func TestOldEventDayCutoffWouldBeWrong(t *testing.T) {
	// (1) Paid just now for an event that starts TODAY. Old rule: refused.
	// Policy: within 48 hours of payment, full refund.
	h := newCheckoutHarness(t)
	h.exec(`UPDATE events SET start_date=current_date WHERE id=$1`, h.event)
	regID, _ := h.paidRegistration()
	if out := h.cancelReg(h.token, regID, planChange, 200); out["refundStatus"] != "pending_offline" {
		t.Fatal(out)
	}
	h.exec(`UPDATE events SET start_date=current_date+10 WHERE id=$1`, h.event) // seats are sold only before the event day
	bookingID := h.paidBooking()
	h.exec(`UPDATE events SET start_date=current_date WHERE id=$1`, h.event)
	h.cancelBooking(bookingID, 200)

	// (2) Paid three days ago for an event a month away. Old rule: allowed
	// with a refund. Policy: the window closed a day ago.
	h2 := newCheckoutHarness(t)
	h2.exec(`UPDATE events SET start_date=current_date+30 WHERE id=$1`, h2.event)
	reg2, _ := h2.paidRegistration()
	h2.exec(`UPDATE registrations SET paid_at = now() - interval '72 hours' WHERE id=$1`, reg2)
	h2.cancelReg(h2.token, reg2, planChange, 409)
	booking2 := h2.paidBooking()
	h2.exec(`UPDATE bookings SET confirmed_at = now() - interval '72 hours' WHERE id=$1`, booking2)
	h2.cancelBooking(booking2, 409)
	if h2.regStatus(reg2) != "paid" || h2.bookingStatus(booking2) != "confirmed" {
		t.Fatal("refused cancels changed something")
	}
}

// §9: a purchase keeps the terms in force when it was paid, even after a
// new policy is published.
func TestPurchaseKeepsTheTermsInForceAtPayment(t *testing.T) {
	h := newCheckoutHarness(t)
	older, _ := h.paidRegistration()
	h.exec(`INSERT INTO refund_policies(version, window_hours, effective_from, source) VALUES ('fixture-24h', 24, now(), 'test')`)
	h.exec(`UPDATE registrations SET paid_at = now() - interval '30 hours' WHERE id=$1`, older)
	// Under the new 24-hour policy this would be refused; its own 48 hours still apply.
	if out := h.cancelReg(h.token, older, planChange, 200); out["refundStatus"] != "pending_offline" {
		t.Fatal(out)
	}
	bookingID := h.paidBooking()
	if n := h.count(`SELECT count(*) FROM bookings WHERE id=$1 AND refund_policy='fixture-24h' AND refund_window_hours=24`, bookingID); n != 1 {
		t.Fatal("a purchase paid after the new policy must carry it")
	}
}

// Purchases paid before any policy took effect are never decided by guess:
// the family is sent to support.
func TestLegacyPurchaseGoesToSupport(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, _ := h.paidRegistration()
	h.exec(`UPDATE registrations SET refund_policy=NULL, refund_window_hours=NULL WHERE id=$1`, regID)
	res := h.cancelReg(h.token, regID, planChange, 409)
	row := h.myEvent(regID)
	if res["code"] != "cannot_cancel" || !strings.Contains(row["cannotCancelWhy"].(string), "support") {
		t.Fatal(res, row)
	}
}
