// Checkpoint 3 slice 6: family cancellation of a paid registration (gap
// analysis #6), through the real handlers and PostgreSQL. Uses the checkout
// harness: the family pays ₹2 for one entry via the Razorpay fixture.
package main

import (
	"sync"
	"testing"
)

// paidRegistration registers the harness person and settles it (₹2).
func (h *checkoutHarness) paidRegistration() (regID, orderID string) {
	h.t.Helper()
	regID, orderID = h.newRegistration()
	if res := h.verifyRegistration(regID, orderID, payFor(orderID), 200); res["status"] != "paid" {
		h.t.Fatal(res)
	}
	return regID, orderID
}

func (h *checkoutHarness) cancelReg(token, regID string, body fields, want int) fields {
	h.t.Helper()
	return h.call("POST", "/api/registrations/"+regID+"/cancel", token, body, want)
}

// myEvent returns the family's My Events row for a registration.
func (h *checkoutHarness) myEvent(regID string) map[string]any {
	h.t.Helper()
	for _, row := range h.list("/api/my/events", h.token) {
		if row["registrationId"] == regID {
			return row
		}
	}
	h.t.Fatalf("registration %s not in My Events", regID)
	return nil
}

var planChange = fields{"reason": "change_of_plan", "note": "exam clash"}

// Eligible + repeated: the place is released exactly once, the refund owed is
// what was captured, the payment row survives, and a second cancel changes
// nothing.
func TestCancelPaidRegistrationReleasesPlaceOnce(t *testing.T) {
	h := newCheckoutHarness(t)
	h.setCapacity(5)
	regID, _ := h.paidRegistration()
	if h.filled() != 1 {
		t.Fatalf("filled %d after payment", h.filled())
	}
	row := h.myEvent(regID)
	if row["status"] != "paid" || row["canCancel"] != true {
		t.Fatalf("before: %v", row)
	}

	out := h.cancelReg(h.token, regID, planChange, 200)
	if out["status"] != "cancelled" || out["refundStatus"] != "pending_offline" || out["refundAmount"] != float64(2) {
		t.Fatal(out)
	}
	if h.filled() != 0 {
		t.Fatalf("place not released: filled %d", h.filled())
	}
	var by, reason, note, refund string
	var amount float64
	if err := h.db.QueryRow(h.ctx, `SELECT cancelled_by, cancel_reason, cancel_note, refund_status, refund_amount
		FROM registrations WHERE id=$1 AND cancelled_at IS NOT NULL`, regID).Scan(&by, &reason, &note, &refund, &amount); err != nil {
		t.Fatal(err)
	}
	if by != "family" || reason != "change_of_plan" || note != "exam clash" || refund != "pending_offline" || amount != 2 {
		t.Fatal(by, reason, note, refund, amount)
	}
	if n := h.count(`SELECT count(*) FROM payments WHERE registration_id=$1 AND status='success' AND payment_id='pay_f1'`, regID); n != 1 {
		t.Fatal("the original payment must be kept for reconciliation")
	}
	if n := h.count(`SELECT count(*) FROM entries WHERE registration_id=$1 AND status='cancelled'`, regID); n != 1 {
		t.Fatal("entry not marked cancelled")
	}

	// Repeated cancel: refused, nothing changes.
	if res := h.cancelReg(h.token, regID, planChange, 409); res["code"] != "cannot_cancel" {
		t.Fatal(res)
	}
	if h.filled() != 0 || h.count(`SELECT count(*) FROM registrations WHERE id=$1 AND refund_amount=2`, regID) != 1 {
		t.Fatal("repeat changed the record")
	}

	row = h.myEvent(regID)
	c, _ := row["cancellation"].(map[string]any)
	if row["status"] != "cancelled" || row["canCancel"] != false || c == nil ||
		c["refundStatus"] != "pending_offline" || c["refundAmount"] != float64(2) || c["reasonLabel"] != "Change of plan" {
		t.Fatalf("My Events after cancel: %v", row)
	}
	// The released place can be taken again by the same person.
	h.draft(h.token, h.person, 201)
	if h.filled() != 1 {
		t.Fatalf("re-entry: filled %d", h.filled())
	}
}

// Ineligible, invalid and wrong-family cancellations change nothing.
func TestCancelRefusals(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, _ := h.paidRegistration()

	if res := h.cancelReg(h.rivalToken, regID, planChange, 404); res["code"] != "not_found" {
		t.Fatal("another family's registration must look absent", res)
	}
	h.cancelReg(h.token, regID, fields{}, 400)
	h.cancelReg(h.token, regID, fields{"reason": "other"}, 400)
	h.cancelReg(h.token, "not-a-uuid", planChange, 404)

	// Past the 48-hour refund window (client policy) the family is sent to
	// support. The window boundary itself is covered in refund_policy_test.go.
	h.exec(`UPDATE registrations SET paid_at = now() - interval '49 hours' WHERE id=$1`, regID)
	if res := h.cancelReg(h.token, regID, planChange, 409); res["code"] != "cannot_cancel" {
		t.Fatal(res)
	}
	row := h.myEvent(regID)
	if row["canCancel"] != false || row["cannotCancelWhy"] == "" {
		t.Fatalf("My Events must say why: %v", row)
	}

	// An unpaid draft is discarded, not cancelled.
	h.exec(`UPDATE people SET dob=current_date-interval '10 years' WHERE id=$1`, h.rivalP)
	draft := h.draft(h.rivalToken, h.rivalP, 201)
	if res := h.cancelReg(h.rivalToken, draft["id"].(string), planChange, 409); res["code"] != "cannot_cancel" {
		t.Fatal(res)
	}
	if h.regStatus(regID) != "paid" || h.count(`SELECT count(*) FROM registrations WHERE cancelled_at IS NOT NULL`) != 0 {
		t.Fatal("a refused cancel changed something")
	}
}

// A second capture racing the cancellation: whichever wins the event lock,
// the registration ends cancelled, the extra money is filed exactly once,
// the cancellation refund covers only the first payment, and the place is
// released once. A replay of the settled payment afterwards changes nothing.
func TestCaptureRacingCancellation(t *testing.T) {
	for run := 0; run < 5; run++ {
		h := newCheckoutHarness(t)
		h.setCapacity(5)
		regID, orderID := h.paidRegistration()
		h.merchant.setPayment("pay_dup", fixturePayment{OrderID: orderID, Status: "captured", Amount: 200})
		hook := fields{"event": "payment.captured", "payload": fields{"payment": fields{"entity": fields{"id": "pay_dup", "order_id": orderID}}}}
		var wg sync.WaitGroup
		codes := make([]int, 2)
		wg.Add(2)
		go func() { defer wg.Done(); codes[0] = h.status("POST", "/api/registrations/"+regID+"/cancel", h.token, planChange) }()
		go func() { defer wg.Done(); codes[1] = h.status("POST", "/api/payments/webhook", "", hook) }()
		wg.Wait()
		if codes[0] != 200 || codes[1] != 200 {
			t.Fatalf("run %d: cancel %d, webhook %d", run, codes[0], codes[1])
		}
		h.captured(orderID, "pay_f1") // replay of the settled payment
		if h.regStatus(regID) != "cancelled" || h.exceptions() != 1 || h.filled() != 0 ||
			h.count(`SELECT count(*) FROM payment_exceptions WHERE payment_id='pay_dup'`) != 1 ||
			h.count(`SELECT count(*) FROM registrations WHERE id=$1 AND refund_amount=2`, regID) != 1 {
			t.Fatalf("run %d: status %s, exceptions %d, filled %d", run, h.regStatus(regID), h.exceptions(), h.filled())
		}
	}
}
