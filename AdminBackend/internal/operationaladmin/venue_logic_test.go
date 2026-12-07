package operationaladmin

import (
	"errors"
	"testing"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

func venueCode(err error) string {
	var apiErr *httpx.APIError
	if errors.As(err, &apiErr) {
		return apiErr.Code
	}
	return ""
}

func TestDecideVenueChange(t *testing.T) {
	cases := []struct {
		name string
		f    VenueFacts
		next string
		code string // "" = allowed
	}{
		{"assign a first venue", VenueFacts{Mode: "onstage"}, "hall-a", ""},
		{"move with no sales", VenueFacts{Mode: "onstage", CurrentHallID: "hall-a"}, "hall-b", ""},
		{"clear with no sales", VenueFacts{Mode: "onstage", CurrentHallID: "hall-a"}, "", ""},
		{"same venue while sold", VenueFacts{Mode: "onstage", CurrentHallID: "hall-a", ActiveBookings: 3}, "hall-a", ""},
		{"online cannot take a venue", VenueFacts{Mode: "online"}, "hall-a", "bad_request"},
		{"online can be cleared", VenueFacts{Mode: "online", CurrentHallID: "hall-a"}, "", ""},
		{"bookings lock the venue", VenueFacts{Mode: "onstage", CurrentHallID: "hall-a", ActiveBookings: 1}, "hall-b", "venue_locked"},
		{"holds lock the venue", VenueFacts{Mode: "onstage", CurrentHallID: "hall-a", LiveHolds: 2}, "", "venue_locked"},
	}
	for _, c := range cases {
		if got := venueCode(DecideVenueChange(c.f, c.next)); got != c.code {
			t.Errorf("%s: code %q, want %q", c.name, got, c.code)
		}
	}
}
