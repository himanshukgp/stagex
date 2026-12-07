// Package myevents returns the family's registrations for the "My Events"
// screen: each registration with its event summary and per-participant entries
// (ClientDesignWeb §6).
package myevents

import (
	"context"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	platauth "github.com/iig/stagex/backend/internal/platform/auth"
	"github.com/iig/stagex/backend/internal/platform/httpx"
	"github.com/iig/stagex/backend/internal/refundpolicy"
	"github.com/iig/stagex/backend/internal/registrations"
)

// RegisteredEvent is one event the family has registered for.
type RegisteredEvent struct {
	RegistrationID string    `json:"registrationId"`
	EventID        string    `json:"eventId"`
	EventName      string    `json:"eventName"`
	City           string    `json:"city"`
	StartDate      time.Time `json:"startDate"`
	// Status is the registration's real state: pending (an unpaid draft,
	// payable until ExpiresAt), expired (a draft whose deadline passed), paid
	// or cancelled. Discarded drafts are not listed at all.
	Status      string     `json:"status"`
	ExpiresAt   *time.Time `json:"expiresAt,omitempty"`
	EventStatus string     `json:"eventStatus"`
	Total       float64    `json:"total"`
	// CouponCode, with each entry's person and category, lets the client
	// resume a draft by asking for the same selection again (the server then
	// returns the same draft and its open payment order).
	CouponCode string `json:"couponCode,omitempty"`
	// CanCancel / CannotCancelWhy are decided by the server
	// (registrations.CanCancel); the client only renders them.
	CanCancel       bool   `json:"canCancel"`
	CannotCancelWhy string `json:"cannotCancelWhy,omitempty"`
	// PaidAt and RefundDeadline: the 48-hour refund window stamped at payment
	// (client policy), so the family sees until when they can cancel.
	PaidAt         *time.Time    `json:"paidAt,omitempty"`
	RefundDeadline *time.Time    `json:"refundDeadline,omitempty"`
	Cancellation   *Cancellation `json:"cancellation,omitempty"`
	Entries        []EntryBrief  `json:"entries"`
	Media          []MediaItem   `json:"media"`        // photos/videos from the Event Admin
	Winners        []Winner      `json:"winners"`      // event-wide podium
	Certificates   []CertItem    `json:"certificates"` // the family's own certificates
}

// Cancellation is what the family sees of a cancelled registration: when,
// why, and where its refund stands (pending_offline until Ops records it,
// then completed with the reference).
type Cancellation struct {
	CancelledAt  *time.Time `json:"cancelledAt,omitempty"`
	CancelledBy  string     `json:"cancelledBy"` // "family" or "ops"
	Reason       string     `json:"reason"`
	ReasonLabel  string     `json:"reasonLabel"`
	RefundStatus string     `json:"refundStatus"`
	RefundAmount float64    `json:"refundAmount"`
	RefundRef    string     `json:"refundRef,omitempty"`
	RefundedAt   *time.Time `json:"refundedAt,omitempty"`
	// Basis and Decision: why a refund is or is not due (policy wording).
	Basis    string `json:"basis,omitempty"`
	Decision string `json:"decision,omitempty"`
}

// MediaItem is a photo/video the Event Admin uploaded for the event.
type MediaItem struct {
	Kind string `json:"kind"`
	URL  string `json:"url"`
}

// Winner is a podium result visible to all participants of the event.
type Winner struct {
	PersonName string `json:"personName"`
	Position   string `json:"position"`
}

// CertItem is one of the family's own certificates for the event.
type CertItem struct {
	PersonName string `json:"personName"`
	Position   string `json:"position"`
	CertCode   string `json:"certCode"`
	FileURL    string `json:"fileUrl,omitempty"`
}

// EntryBrief is a participant entry within a registered event.
type EntryBrief struct {
	EntryID         string `json:"entryId"`
	PersonID        string `json:"personId"`
	EventCategoryID string `json:"eventCategoryId"`
	PersonName      string `json:"personName"`
	CategoryName    string `json:"categoryName"`
	EntryCode       string `json:"entryCode"`
	Note            string `json:"note,omitempty"`
	PhotoURL        string `json:"eventPhotoUrl,omitempty"`
}

// Service reads the family's registrations.
type Service struct{ pool *pgxpool.Pool }

// NewService builds a myevents Service.
func NewService(pool *pgxpool.Pool) *Service { return &Service{pool: pool} }

// List returns every registration for the family, newest first, each with its
// entries attached.
func (s *Service) List(ctx context.Context, familyID string) ([]RegisteredEvent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id, e.id, e.name, e.city, e.start_date,
		       CASE WHEN r.status IN ('pending','held')
		            THEN CASE WHEN COALESCE(r.expires_at > now(), false) THEN 'pending' ELSE 'expired' END
		            ELSE r.status END,
		       CASE WHEN r.status IN ('pending','held') THEN r.expires_at END,
		       e.status, r.total, COALESCE(r.coupon_code,''),
		       r.status, r.cancelled_at, r.cancelled_by, r.cancel_reason,
		       r.refund_status, r.refund_amount, r.refund_ref, r.refunded_at,
		       r.refund_basis, r.refund_decision, r.paid_at, r.refund_policy, r.refund_window_hours, now()
		FROM registrations r
		JOIN events e ON e.id = r.event_id
		WHERE r.family_id = $1 AND r.status <> 'discarded'
		ORDER BY r.created_at DESC`, familyID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	out := []RegisteredEvent{}
	index := map[string]int{}
	eventIndex := map[string][]int{} // eventID -> positions in out
	for rows.Next() {
		var re RegisteredEvent
		var rawStatus string
		var c Cancellation
		var version *string
		var window *int
		var dbNow time.Time
		if err := rows.Scan(&re.RegistrationID, &re.EventID, &re.EventName, &re.City,
			&re.StartDate, &re.Status, &re.ExpiresAt, &re.EventStatus, &re.Total, &re.CouponCode,
			&rawStatus, &c.CancelledAt, &c.CancelledBy, &c.Reason,
			&c.RefundStatus, &c.RefundAmount, &c.RefundRef, &c.RefundedAt,
			&c.Basis, &c.Decision, &re.PaidAt, &version, &window, &dbNow); err != nil {
			return nil, err
		}
		st := registrations.CancelState{Status: rawStatus, PaidAt: re.PaidAt}
		if version != nil && window != nil {
			st.Terms = refundpolicy.Terms{Version: *version, WindowHours: *window}
		}
		// Judged at the database clock, exactly as the cancel endpoint judges it.
		ok, deadline, why := registrations.CanCancel(st, dbNow)
		if re.Status == "paid" {
			re.CanCancel, re.CannotCancelWhy = ok, why
			if !deadline.IsZero() {
				re.RefundDeadline = &deadline
			}
		}
		if rawStatus == "cancelled" {
			if c.CancelledBy != "family" && c.CancelledBy != "" {
				c.CancelledBy = "ops" // never show an admin's email to families
			}
			c.ReasonLabel = registrations.CancellationReasons[c.Reason]
			re.Cancellation = &c
		}
		re.Entries = []EntryBrief{}
		re.Media = []MediaItem{}
		re.Winners = []Winner{}
		re.Certificates = []CertItem{}
		index[re.RegistrationID] = len(out)
		eventIndex[re.EventID] = append(eventIndex[re.EventID], len(out))
		out = append(out, re)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	eventIDs := make([]string, 0, len(eventIndex))
	for id := range eventIndex {
		eventIDs = append(eventIDs, id)
	}

	// Attach entries in a second query to avoid N+1 while keeping the code clear.
	entryRows, err := s.pool.Query(ctx, `
		SELECT en.registration_id, en.id, en.person_id, en.event_category_id, p.name, c.name, en.entry_code,
		       COALESCE(en.note,''), COALESCE(en.event_photo_url,'')
		FROM entries en
		JOIN registrations r ON r.id = en.registration_id
		JOIN people p ON p.id = en.person_id
		JOIN event_categories ec ON ec.id = en.event_category_id
		JOIN admin_categories c ON c.id = ec.category_id
		WHERE r.family_id = $1`, familyID)
	if err != nil {
		return nil, err
	}
	defer entryRows.Close()
	for entryRows.Next() {
		var regID string
		var eb EntryBrief
		if err := entryRows.Scan(&regID, &eb.EntryID, &eb.PersonID, &eb.EventCategoryID, &eb.PersonName, &eb.CategoryName,
			&eb.EntryCode, &eb.Note, &eb.PhotoURL); err != nil {
			return nil, err
		}
		if i, ok := index[regID]; ok {
			out[i].Entries = append(out[i].Entries, eb)
		}
	}
	if err := entryRows.Err(); err != nil {
		return nil, err
	}

	// Media uploaded by the Event Admin, visible to all participants.
	mediaRows, err := s.pool.Query(ctx,
		`SELECT event_id, kind, url FROM admin_event_media WHERE event_id = ANY($1::uuid[]) ORDER BY created_at DESC`, eventIDs)
	if err == nil {
		for mediaRows.Next() {
			var evID string
			var m MediaItem
			if err := mediaRows.Scan(&evID, &m.Kind, &m.URL); err != nil {
				mediaRows.Close()
				return nil, err
			}
			for _, i := range eventIndex[evID] {
				out[i].Media = append(out[i].Media, m)
			}
		}
		mediaRows.Close()
	}

	// Event-wide podium (visible to everyone).
	winnerRows, err := s.pool.Query(ctx, `
		SELECT ct.event_id, p.name, ct.position FROM certificates ct
		JOIN people p ON p.id = ct.person_id
		WHERE ct.event_id = ANY($1::uuid[]) AND ct.position IN ('gold','silver','bronze')
		ORDER BY CASE ct.position WHEN 'gold' THEN 1 WHEN 'silver' THEN 2 ELSE 3 END`, eventIDs)
	if err == nil {
		for winnerRows.Next() {
			var evID string
			var wn Winner
			if err := winnerRows.Scan(&evID, &wn.PersonName, &wn.Position); err != nil {
				winnerRows.Close()
				return nil, err
			}
			for _, i := range eventIndex[evID] {
				out[i].Winners = append(out[i].Winners, wn)
			}
		}
		winnerRows.Close()
	}

	// The family's own certificates for these events (with the viewable link).
	certRows, err := s.pool.Query(ctx, `
		SELECT ct.event_id, p.name, ct.position, ct.cert_code, COALESCE(ct.file_url,'')
		FROM certificates ct JOIN people p ON p.id = ct.person_id
		WHERE p.family_id = $1 AND ct.event_id = ANY($2::uuid[])`, familyID, eventIDs)
	if err == nil {
		for certRows.Next() {
			var evID string
			var c CertItem
			if err := certRows.Scan(&evID, &c.PersonName, &c.Position, &c.CertCode, &c.FileURL); err != nil {
				certRows.Close()
				return nil, err
			}
			for _, i := range eventIndex[evID] {
				out[i].Certificates = append(out[i].Certificates, c)
			}
		}
		certRows.Close()
	}

	return out, nil
}

// Controller adapts HTTP to the myevents Service.
type Controller struct{ svc *Service }

// NewController builds a myevents Controller.
func NewController(svc *Service) *Controller { return &Controller{svc: svc} }

// RegisterRoutes wires the protected My Events endpoint.
func RegisterRoutes(mux *http.ServeMux, c *Controller, protect func(http.Handler) http.Handler) {
	mux.Handle("GET /api/my/events", protect(http.HandlerFunc(c.list)))
}

func (c *Controller) list(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	data, err := c.svc.List(r.Context(), id.AccountID)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, data)
}
