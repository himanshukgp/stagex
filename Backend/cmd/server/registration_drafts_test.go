// Checkpoint 3 regressions for performer registration drafts, duplicate
// entries and shared event capacity (gap analysis #4, #5, A1), through the
// real HTTP handlers and PostgreSQL. Uses the checkout harness.
package main

import (
	"sync"
	"testing"
	"time"
)

func (h *checkoutHarness) draft(token, person string, want int) fields {
	h.t.Helper()
	return h.call("POST", "/api/registrations", token,
		fields{"eventId": h.event, "entries": []fields{{"personId": person, "eventCategoryId": h.category}}}, want)
}

func (h *checkoutHarness) setCapacity(total int) {
	h.t.Helper()
	h.exec(`UPDATE events SET slots_total=$2, slots_prefilled=0 WHERE id=$1`, h.event, total)
}

func (h *checkoutHarness) filled() int {
	return h.count(`SELECT slots_filled FROM v_event_capacity WHERE event_id=$1`, h.event)
}

func (h *checkoutHarness) expire(regID string) {
	h.t.Helper()
	h.exec(`UPDATE registrations SET expires_at=now()-interval '1 minute' WHERE id=$1`, regID)
}

// #4: refresh, double-click or going back and forward yields ONE payable
// draft; changing the selection replaces it rather than stacking another.
func TestRepeatedContinueReusesOneDraft(t *testing.T) {
	h := newCheckoutHarness(t)
	first := h.draft(h.token, h.person, 201)
	again := h.draft(h.token, h.person, 201)
	if first["id"] != again["id"] || h.count(`SELECT count(*) FROM registrations WHERE family_id=$1`, h.family) != 1 {
		t.Fatalf("second click made another draft: %v vs %v", first["id"], again["id"])
	}
	if first["expiresAt"] == nil || first["status"] != "pending" {
		t.Fatalf("draft has no deadline: %v", first)
	}
	// An open order survives "back": the same draft and the same order.
	o1 := h.post("/api/payments/order", fields{"registrationId": first["id"]}, 201)
	h.draft(h.token, h.person, 201)
	o2 := h.post("/api/payments/order", fields{"registrationId": first["id"]}, 201)
	if o1["orderRef"] != o2["orderRef"] || h.merchant.orderCount() != 1 {
		t.Fatal("going back lost the in-flight order")
	}
	// A different selection (here, a coupon) discards the old draft.
	// valid_from is backdated: the API compares it with its own clock, which
	// may trail the database's.
	h.exec(`INSERT INTO admin_coupons(code,discount_type,value,valid_from) VALUES ('TESTFLAT1','flat',1,now()-interval '1 day') ON CONFLICT DO NOTHING`)
	changed := h.call("POST", "/api/registrations", h.token, fields{"eventId": h.event, "couponCode": "TESTFLAT1",
		"entries": []fields{{"personId": h.person, "eventCategoryId": h.category}}}, 201)
	if changed["id"] == first["id"] {
		t.Fatal("a changed selection reused the old draft")
	}
	if s := h.regStatus(first["id"].(string)); s != "discarded" {
		t.Fatalf("old draft status %s", s)
	}
	if n := h.count(`SELECT count(*) FROM registrations WHERE family_id=$1 AND status='pending' AND expires_at>now()`, h.family); n != 1 {
		t.Fatalf("%d active drafts", n)
	}
}

// #4: drafts expire; an expired draft cannot be paid, frees its slot, and the
// family can discard a draft explicitly.
func TestDraftExpiryAndDiscard(t *testing.T) {
	h := newCheckoutHarness(t)
	h.setCapacity(1)
	d := h.draft(h.token, h.person, 201)
	if h.filled() != 1 {
		t.Fatalf("draft does not reserve its slot: %d", h.filled())
	}
	h.draft(h.rivalToken, h.rivalP, 409) // event full while the draft lives
	h.expire(d["id"].(string))
	if h.filled() != 0 {
		t.Fatal("expired draft still holds a slot")
	}
	if res := h.post("/api/payments/order", fields{"registrationId": d["id"]}, 409); res["code"] != "draft_expired" {
		t.Fatal(res)
	}
	r := h.draft(h.rivalToken, h.rivalP, 201)
	h.call("DELETE", "/api/registrations/"+r["id"].(string), h.token, nil, 404) // not this family's
	h.call("DELETE", "/api/registrations/"+r["id"].(string), h.rivalToken, nil, 200)
	if h.regStatus(r["id"].(string)) != "discarded" || h.filled() != 0 {
		t.Fatal("discard did not release the slot")
	}
	h.call("DELETE", "/api/registrations/"+r["id"].(string), h.rivalToken, nil, 200) // idempotent
}

// A capture that lands after the draft expired is honoured if the slot is
// still free, and filed as a refund exception if someone else took it.
func TestCaptureAfterDraftExpiry(t *testing.T) {
	h := newCheckoutHarness(t)
	h.setCapacity(1)
	regID, orderID := h.newRegistration()
	h.expire(regID)
	h.captured(orderID, "pay_f1")
	if h.regStatus(regID) != "paid" || h.exceptions() != 0 || h.filled() != 1 {
		t.Fatalf("late capture with room: status %s exceptions %d", h.regStatus(regID), h.exceptions())
	}

	h2 := newCheckoutHarness(t)
	h2.setCapacity(1)
	regID, orderID = h2.newRegistration()
	h2.expire(regID)
	h2.draft(h2.rivalToken, h2.rivalP, 201) // the rival takes the freed slot
	h2.captured(orderID, "pay_f1")
	if h2.regStatus(regID) != "pending" || h2.exceptions() != 1 || h2.filled() != 1 {
		t.Fatalf("late capture without room: status %s exceptions %d filled %d", h2.regStatus(regID), h2.exceptions(), h2.filled())
	}
}

// #5: one person cannot hold two active entries in the same category.
func TestPersonCannotEnterSameCategoryTwice(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, orderID := h.newRegistration()
	h.verifyRegistration(regID, orderID, "pay_f1", 200)
	if res := h.draft(h.token, h.person, 409); res["code"] != "already_registered" {
		t.Fatal(res)
	}
	// Two people of one family in one checkout is fine; the same person twice is not.
	h.call("POST", "/api/registrations", h.rivalToken, fields{"eventId": h.event, "entries": []fields{
		{"personId": h.rivalP, "eventCategoryId": h.category}, {"personId": h.rivalP, "eventCategoryId": h.category}}}, 400)
}

// A1: two families racing for the last slot get exactly one draft.
func TestLastSlotRaceAllocatesOnce(t *testing.T) {
	h := newCheckoutHarness(t)
	h.setCapacity(1)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, c := range []struct{ token, person string }{{h.token, h.person}, {h.rivalToken, h.rivalP}} {
		wg.Add(1)
		go func(i int, token, person string) {
			defer wg.Done()
			codes[i] = h.status("POST", "/api/registrations", token,
				fields{"eventId": h.event, "entries": []fields{{"personId": person, "eventCategoryId": h.category}}})
		}(i, c.token, c.person)
	}
	wg.Wait()
	if !((codes[0] == 201 && codes[1] == 409) || (codes[0] == 409 && codes[1] == 201)) || h.filled() != 1 {
		t.Fatalf("race results %v, filled %d", codes, h.filled())
	}
	if pre := h.count(`SELECT slots_prefilled FROM events WHERE id=$1`, h.event); pre != 0 {
		t.Fatal(pre)
	}
}

// A1: offline (admin-entered) and online entries share one capacity. This
// replays exactly what AdminBackend eventadmin/offline.go does in its
// transaction (claim, then insert a paid registration and entry) while an
// online buyer asks for the last place. The online request must wait on the
// shared lock and then see the event full; with the offline side rolled back
// it gets the place instead.
func TestOfflineAndOnlineShareCapacity(t *testing.T) {
	for _, commit := range []bool{true, false} {
		h := newCheckoutHarness(t)
		h.setCapacity(1)
		tx, err := h.db.Begin(h.ctx)
		if err != nil {
			t.Fatal(err)
		}
		var room bool
		if err := tx.QueryRow(h.ctx, `SELECT stagex_claim_capacity($1,1)`, h.event).Scan(&room); err != nil || !room {
			t.Fatalf("offline claim: %v %v", room, err)
		}
		var regID string
		if err := tx.QueryRow(h.ctx, `INSERT INTO registrations(family_id,event_id,status,subtotal,total) VALUES ($1,$2,'paid',2,2) RETURNING id`, h.rivalFamily, h.event).Scan(&regID); err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(h.ctx, `INSERT INTO entries(registration_id,person_id,event_category_id,entry_code) VALUES ($1,$2,$3,'SX-OFFLN')`, regID, h.rivalP, h.category); err != nil {
			t.Fatal(err)
		}
		online := make(chan int, 1)
		go func() {
			online <- h.status("POST", "/api/registrations", h.token,
				fields{"eventId": h.event, "entries": []fields{{"personId": h.person, "eventCategoryId": h.category}}})
		}()
		select {
		case code := <-online:
			t.Fatalf("online draft did not wait for the offline transaction: HTTP %d", code)
		case <-time.After(300 * time.Millisecond):
		}
		want := 409
		if commit {
			err = tx.Commit(h.ctx)
		} else {
			err = tx.Rollback(h.ctx)
			want = 201
		}
		if err != nil {
			t.Fatal(err)
		}
		if code := <-online; code != want || h.filled() != 1 {
			t.Fatalf("commit=%v: online got HTTP %d (want %d), filled %d", commit, code, want, h.filled())
		}
	}
}

// #3/#4: "Complete payment" in My Events resubmits the listed selection; the
// server answers with the SAME draft and the SAME open gateway order, so the
// buyer resumes rather than starting a second purchase.
func TestResumeFromMyEventsReusesDraftAndOrder(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, orderID := h.newRegistration()
	list := h.list("/api/my/events", h.token)
	if len(list) != 1 || list[0]["status"] != "pending" || list[0]["expiresAt"] == nil {
		t.Fatalf("my events: %v", list)
	}
	var entries []fields
	for _, raw := range list[0]["entries"].([]any) {
		en := raw.(map[string]any)
		entries = append(entries, fields{"personId": en["personId"], "eventCategoryId": en["eventCategoryId"]})
	}
	resumed := h.post("/api/registrations", fields{"eventId": list[0]["eventId"], "couponCode": list[0]["couponCode"], "entries": entries}, 201)
	order := h.post("/api/payments/order", fields{"registrationId": resumed["id"]}, 201)
	if resumed["id"] != regID || order["orderRef"] != orderID || h.merchant.orderCount() != 1 {
		t.Fatalf("resume made a new purchase: %v / %v", resumed["id"], order["orderRef"])
	}
	// Discarding from My Events hides the draft.
	h.call("DELETE", "/api/registrations/"+regID, h.token, nil, 200)
	if list := h.list("/api/my/events", h.token); len(list) != 0 {
		t.Fatalf("discarded draft still listed: %v", list)
	}
}

// A2: My Events reports the real state of each registration.
func TestMyEventsReportsRealStatus(t *testing.T) {
	h := newCheckoutHarness(t)
	regID, _ := h.newRegistration()
	h.expire(regID)
	list := h.list("/api/my/events", h.token)
	if len(list) != 1 || list[0]["status"] != "expired" || list[0]["registrationId"] != regID {
		t.Fatalf("my events: %v", list)
	}
}
