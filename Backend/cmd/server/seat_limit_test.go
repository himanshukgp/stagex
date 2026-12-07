// Checkpoint 3: the ten-seat family allowance counts live holds as well as
// booked seats (gap analysis #5), through the real hold handler and
// PostgreSQL. Uses the checkout harness.
package main

import (
	"sync"
	"testing"

	"github.com/iig/stagex/backend/internal/tickets"
)

// sellableSeats returns n sellable seat ids in the harness event's hall.
func (h *checkoutHarness) sellableSeats(n int) []string {
	h.t.Helper()
	rows, err := h.db.Query(h.ctx, `
		SELECT s.id FROM admin_hall_seats s
		JOIN admin_hall_seat_maps m ON m.id = s.seat_map_id AND m.status = 'published'
		JOIN events e ON e.hall_id = m.hall_id AND e.id = $1
		WHERE s.is_active AND s.kind <> 'house'
		ORDER BY s.id LIMIT $2`, h.event, n)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			h.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != n {
		h.t.Fatalf("hall has %d sellable seats, need %d", len(ids), n)
	}
	return ids
}

func (h *checkoutHarness) hold(token string, seats []string, want int) fields {
	h.t.Helper()
	return h.call("POST", "/api/tickets/hold", token, fields{"eventId": h.event, "seatIds": seats}, want)
}

// Two tabs: ten seats held in one leave no allowance for the other, until the
// first hold lapses. Extending a selection you already hold still works.
func TestFamilySeatLimitCountsLiveHolds(t *testing.T) {
	h := newCheckoutHarness(t)
	seats := h.sellableSeats(tickets.MaxSeatsPerAccount + 2)
	tabA := seats[:tickets.MaxSeatsPerAccount]
	tabB := seats[tickets.MaxSeatsPerAccount:]

	first := h.hold(h.token, tabA, 201)
	if res := h.hold(h.token, tabB[:1], 409); res["code"] != "seat_limit" {
		t.Fatalf("second tab got %v", res)
	}
	// Re-holding seats already held by this family is not "more" seats.
	h.hold(h.token, tabA[:3], 201)
	// Another family is unaffected by this family's allowance.
	h.hold(h.rivalToken, tabB[:1], 201)

	// Once tab A's hold lapses (by the clock: nothing sweeps it), tab B may hold.
	h.exec(`UPDATE event_seat_status SET hold_expires_at = now() - interval '1 minute' WHERE hold_group_id = $1`, first["holdGroupId"])
	h.exec(`UPDATE event_seat_status SET hold_expires_at = now() - interval '1 minute' WHERE event_id = $1 AND held_by = $2`, h.event, h.family)
	h.hold(h.token, tabB[1:], 201)
}

// Booked seats and live holds add up: 9 booked + 1 held is the limit.
func TestFamilySeatLimitCountsBookedPlusHeld(t *testing.T) {
	h := newCheckoutHarness(t)
	seats := h.sellableSeats(tickets.MaxSeatsPerAccount + 1)
	// Nine seats already sold to the family (as a confirmed booking would leave them).
	var bookingID string
	h.scan(&bookingID, `INSERT INTO bookings(family_id, event_id, hold_group_id, status, seat_count, reference, hold_expires_at, confirmed_at)
		VALUES ($1,$2,gen_random_uuid(),'confirmed',9,'SXB-LIMIT',now(),now()) RETURNING id`, h.family, h.event)
	h.exec(`INSERT INTO event_seat_status(event_id, seat_id, status, booking_id)
		SELECT $1, unnest($2::uuid[]), 'booked', $3`, h.event, seats[:9], bookingID)
	h.hold(h.token, seats[9:10], 201)
	if res := h.hold(h.token, seats[10:11], 409); res["code"] != "seat_limit" {
		t.Fatalf("eleventh seat: %v", res)
	}
}

// Two tabs racing: 6 + 6 seats at the same moment. The family lock serializes
// them, so exactly one wins.
func TestFamilySeatLimitParallelTabs(t *testing.T) {
	h := newCheckoutHarness(t)
	seats := h.sellableSeats(12)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	for i, sel := range [][]string{seats[:6], seats[6:]} {
		wg.Add(1)
		go func(i int, sel []string) {
			defer wg.Done()
			codes[i] = h.status("POST", "/api/tickets/hold", h.token, fields{"eventId": h.event, "seatIds": sel})
		}(i, sel)
	}
	wg.Wait()
	if !((codes[0] == 201 && codes[1] == 409) || (codes[0] == 409 && codes[1] == 201)) {
		t.Fatalf("parallel tabs: %v", codes)
	}
	if n := h.count(`SELECT count(*) FROM event_seat_status WHERE event_id=$1 AND held_by=$2 AND status='held'`, h.event, h.family); n != 6 {
		t.Fatalf("%d seats held", n)
	}
}
