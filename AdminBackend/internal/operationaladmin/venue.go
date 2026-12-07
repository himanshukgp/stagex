package operationaladmin

// Event-to-venue assignment (checkpoint 3).
//
// events.hall_id has existed since participant migration 002, but until now
// nothing in either admin console could set it: only seeded events had a
// venue, so a newly created in-person event could never open seat booking.
// Ops assigns the venue here. The hall's PUBLISHED seat map then drives both
// what the participant event page shows and what seat booking sells.
//
// Concurrency: the change runs in one transaction holding the event row FOR
// UPDATE, and the participant API's HoldSeats takes the same row FOR SHARE.
// So a hold being placed and a venue change can never interleave: one waits
// for the other, and the venue check sees every committed hold.

import (
	"context"
	"errors"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// EventVenue is the venue panel on the Ops event screen.
type EventVenue struct {
	EventID        string `json:"eventId"`
	Mode           string `json:"mode"`
	HallID         string `json:"hallId"`
	HallName       string `json:"hallName"`
	HallCity       string `json:"hallCity"`
	SeatMapStatus  string `json:"seatMapStatus"` // "" (none) | draft | published
	ActiveBookings int    `json:"activeBookings"`
	LiveHolds      int    `json:"liveHolds"`
	// Locked is true when the venue cannot be changed right now (see
	// DecideVenueChange); the UI disables the picker and says why.
	Locked bool `json:"locked"`
}

type venueService struct{ pool *pgxpool.Pool }

type queryer interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// load reads the venue facts for one event. lock=true (inside a transaction)
// takes the event row FOR UPDATE first.
func (s venueService) load(ctx context.Context, q queryer, eventID string, lock bool) (*EventVenue, error) {
	sql := `SELECT e.id, e.mode, COALESCE(e.hall_id::text,'') FROM events e WHERE e.id = $1`
	if lock {
		sql += ` FOR UPDATE`
	}
	v := &EventVenue{}
	err := q.QueryRow(ctx, sql, eventID).Scan(&v.EventID, &v.Mode, &v.HallID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, httpx.ErrNotFound("event not found")
	}
	if err != nil {
		return nil, err
	}
	if v.HallID != "" {
		if err := q.QueryRow(ctx, `
			SELECT h.name, h.city, COALESCE((SELECT m.status FROM admin_hall_seat_maps m WHERE m.hall_id = h.id), '')
			FROM admin_halls h WHERE h.id = $1`, v.HallID).Scan(&v.HallName, &v.HallCity, &v.SeatMapStatus); err != nil {
			return nil, err
		}
	}
	if err := q.QueryRow(ctx, `
		SELECT count(*) FROM bookings
		WHERE event_id = $1 AND status IN ('pending_payment','payment_processing','confirmed')`,
		eventID).Scan(&v.ActiveBookings); err != nil {
		return nil, err
	}
	// Holds are judged by OccupancyStatus (time rule + payment grace), the same
	// rule the participant API applies; status='held' only narrows the scan.
	rows, err := q.Query(ctx, `
		SELECT ess.hold_expires_at,
		       EXISTS (SELECT 1 FROM bookings b WHERE b.hold_group_id = ess.hold_group_id AND b.status = 'payment_processing')
		FROM event_seat_status ess
		WHERE ess.event_id = $1 AND ess.status = 'held' AND ess.hold_expires_at IS NOT NULL`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	for rows.Next() {
		f := SeatFacts{IsActive: true, ESSStatus: "held"}
		if err := rows.Scan(&f.HoldExpiresAt, &f.PaymentInFlight); err != nil {
			return nil, err
		}
		if OccupancyStatus(f, now, reportPaymentGrace) == OccHeld {
			v.LiveHolds++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Mirrors DecideVenueChange's lock: sales on the current hall.
	v.Locked = v.ActiveBookings > 0 || v.LiveHolds > 0
	return v, nil
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func isUUID(s string) bool { return uuidPattern.MatchString(s) }

func (v *EventVenue) facts() VenueFacts {
	return VenueFacts{Mode: v.Mode, CurrentHallID: v.HallID, ActiveBookings: v.ActiveBookings, LiveHolds: v.LiveHolds}
}

func (s venueService) get(ctx context.Context, eventID string) (*EventVenue, error) {
	return s.load(ctx, s.pool, eventID, false)
}

// assign sets (or, with hallID "", clears) the event's venue.
func (s venueService) assign(ctx context.Context, eventID, hallID string) (*EventVenue, error) {
	var out *EventVenue
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		v, err := s.load(ctx, tx, eventID, true)
		if err != nil {
			return err
		}
		if err := DecideVenueChange(v.facts(), hallID); err != nil {
			return err
		}
		if hallID != "" && hallID != v.HallID {
			var active bool
			err := tx.QueryRow(ctx, `SELECT is_active FROM admin_halls WHERE id = $1`, hallID).Scan(&active)
			if errors.Is(err, pgx.ErrNoRows) {
				return httpx.ErrBadRequest("unknown hall")
			}
			if err != nil {
				return err
			}
			if !active {
				return httpx.ErrBadRequest("that hall is inactive")
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE events SET hall_id = NULLIF($2,'')::uuid, updated_at = now() WHERE id = $1`,
			eventID, hallID); err != nil {
			return err
		}
		out, err = s.load(ctx, tx, eventID, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

func registerVenue(mux *http.ServeMux, pool *pgxpool.Pool, guard func(http.Handler) http.Handler) {
	svc := venueService{pool}
	mux.Handle("GET /admin/ops/events/{id}/venue", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isUUID(r.PathValue("id")) {
			httpx.Error(w, httpx.ErrNotFound("event not found"))
			return
		}
		data, err := svc.get(r.Context(), r.PathValue("id"))
		respond(w, data, err)
	})))
	mux.Handle("PUT /admin/ops/events/{id}/venue", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			HallID string `json:"hallId"`
		}
		if err := httpx.Decode(r, &body); err != nil {
			httpx.Error(w, err)
			return
		}
		if !isUUID(r.PathValue("id")) || (body.HallID != "" && !isUUID(body.HallID)) {
			httpx.Error(w, httpx.ErrBadRequest("invalid event or hall id"))
			return
		}
		data, err := svc.assign(r.Context(), r.PathValue("id"), body.HallID)
		respond(w, data, err)
	})))
}
