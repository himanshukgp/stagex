package operationaladmin

import (
	"fmt"
	"net/http"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// VenueFacts is what decides whether an event's venue may change.
type VenueFacts struct {
	Mode           string // onstage | online
	CurrentHallID  string // "" = no venue assigned
	ActiveBookings int    // pending_payment, payment_processing or confirmed
	LiveHolds      int    // seats held right now (time rule plus payment grace)
}

// DecideVenueChange is the one rule for assigning an event to a hall
// (checkpoint 3: event-to-venue mapping).
//
//   - Re-saving the current venue is a no-op and always allowed.
//   - An online event has no venue; it can only be cleared.
//   - While the current hall has live holds or active bookings the venue is
//     LOCKED. Moving would silently re-point those seats at another hall's
//     layout (seat ids belong to one hall's arrangement) or strand paid
//     tickets. Cancelled and expired bookings do not lock it: they keep their
//     own seat snapshots in booking_items.
func DecideVenueChange(f VenueFacts, nextHallID string) error {
	if nextHallID == f.CurrentHallID {
		return nil
	}
	if f.Mode == "online" && nextHallID != "" {
		return httpx.ErrBadRequest("an online event has no venue — switch the event to on-stage first")
	}
	if f.ActiveBookings > 0 || f.LiveHolds > 0 {
		return httpx.NewError(http.StatusConflict, "venue_locked", fmt.Sprintf(
			"the current venue has %d active booking(s) and %d held seat(s); cancel or refund them before changing the venue",
			f.ActiveBookings, f.LiveHolds))
	}
	return nil
}
