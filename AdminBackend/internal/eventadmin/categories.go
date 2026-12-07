package eventadmin

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/iig/stagex/adminbackend/internal/platform/auth"
	"github.com/iig/stagex/adminbackend/internal/platform/httpx"
)

// EventCategory is a category slot inside an event (age-banded).
type EventCategory struct {
	ID                string  `json:"id"`
	CategoryID        string  `json:"categoryId"`
	CategoryName      string  `json:"categoryName"`
	AgeBandID         string  `json:"ageBandId"`
	AgeBandLabel      string  `json:"ageBandLabel"`
	ParticipationType string  `json:"participationType"`
	Fee               float64 `json:"fee"`
}

type addCategoryRequest struct {
	CategoryID        string  `json:"categoryId"`
	AgeBandID         string  `json:"ageBandId"`
	ParticipationType string  `json:"participationType"`
	Fee               float64 `json:"fee"`
}

// refItem is a lightweight {id,label} option for the category builder.
type refItem struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

type categoryService struct{ pool *pgxpool.Pool }

// ownsEvent verifies the event belongs to the admin before any mutation.
func (s categoryService) ownsEvent(ctx context.Context, adminID, eventID string) (bool, error) {
	var n int
	err := s.pool.QueryRow(ctx,
		`SELECT COUNT(*) FROM events WHERE id=$1 AND created_by=$2`, eventID, adminID).Scan(&n)
	return n > 0, err
}

func (s categoryService) list(ctx context.Context, adminID, eventID string) ([]EventCategory, error) {
	ok, err := s.ownsEvent(ctx, adminID, eventID)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, httpx.ErrNotFound("event not found or not yours")
	}
	rows, err := s.pool.Query(ctx, `
		SELECT ec.id, c.id, c.name, ab.id, ab.label, ec.participation_type, ec.fee
		FROM event_categories ec
		JOIN admin_categories c ON c.id = ec.category_id
		JOIN admin_age_bands ab ON ab.id = ec.age_band_id
		WHERE ec.event_id = $1 ORDER BY c.name`, eventID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EventCategory{}
	for rows.Next() {
		var e EventCategory
		if err := rows.Scan(&e.ID, &e.CategoryID, &e.CategoryName, &e.AgeBandID,
			&e.AgeBandLabel, &e.ParticipationType, &e.Fee); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s categoryService) add(ctx context.Context, adminID, eventID string, req addCategoryRequest) error {
	ok, err := s.ownsEvent(ctx, adminID, eventID)
	if err != nil {
		return err
	}
	if !ok {
		return httpx.ErrNotFound("event not found or not yours")
	}
	if req.CategoryID == "" || req.AgeBandID == "" {
		return httpx.ErrBadRequest("categoryId and ageBandId are required")
	}
	if req.ParticipationType == "" {
		req.ParticipationType = "solo"
	}
	if err := DecideCategoryEdit(CategoryState{ParticipationType: req.ParticipationType},
		CategoryEdit{ParticipationType: req.ParticipationType, Fee: req.Fee}); err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO event_categories (event_id, category_id, age_band_id, participation_type, fee)
		VALUES ($1,$2,$3,$4,$5)`,
		eventID, req.CategoryID, req.AgeBandID, req.ParticipationType, req.Fee)
	return err
}

// withCategory runs fn in one transaction holding, in order, the event's
// capacity lock (participant migration 011, the same lock new registration
// drafts take) and the category row. So an edit and a registration into the
// same category serialize: the entry counts fn sees cannot go stale.
func (s categoryService) withCategory(ctx context.Context, adminID, ecID string, fn func(pgx.Tx, CategoryState) error) error {
	if !isUUID(ecID) {
		return httpx.ErrNotFound("category not found or not yours")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var eventID string
		err := tx.QueryRow(ctx, `SELECT ec.event_id FROM event_categories ec JOIN events e ON e.id = ec.event_id
			WHERE ec.id = $1 AND e.created_by = $2`, ecID, adminID).Scan(&eventID)
		if errors.Is(err, pgx.ErrNoRows) {
			return httpx.ErrNotFound("category not found or not yours")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `SELECT stagex_lock_event_capacity($1)`, eventID); err != nil {
			return err
		}
		var st CategoryState
		if err := tx.QueryRow(ctx, `
			SELECT ec.participation_type, ec.fee,
			       (SELECT count(*) FROM entries en JOIN registrations r ON r.id = en.registration_id
			        WHERE en.event_category_id = ec.id AND en.status = 'active'
			          AND (r.status = 'paid' OR (r.status IN ('pending','held') AND r.expires_at > now()))),
			       (SELECT count(*) FROM entries en WHERE en.event_category_id = ec.id)
			FROM event_categories ec WHERE ec.id = $1 FOR UPDATE`, ecID).
			Scan(&st.ParticipationType, &st.Fee, &st.ActiveEntries, &st.AnyEntries); err != nil {
			return err
		}
		return fn(tx, st)
	})
}

// update changes a category's type and/or fee (PATCH, gap analysis #2, A3).
func (s categoryService) update(ctx context.Context, adminID, ecID string, req CategoryEdit) error {
	return s.withCategory(ctx, adminID, ecID, func(tx pgx.Tx, st CategoryState) error {
		if err := DecideCategoryEdit(st, req); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE event_categories SET participation_type=$2, fee=$3 WHERE id=$1`,
			ecID, req.ParticipationType, req.Fee)
		return err
	})
}

// remove deletes an event category the admin owns, unless any registration
// ever referenced it (DecideCategoryRemoval).
func (s categoryService) remove(ctx context.Context, adminID, ecID string) error {
	return s.withCategory(ctx, adminID, ecID, func(tx pgx.Tx, st CategoryState) error {
		if err := DecideCategoryRemoval(st); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM event_categories WHERE id=$1`, ecID)
		return err
	})
}

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func isUUID(s string) bool { return uuidPattern.MatchString(s) }

func (s categoryService) refCategories(ctx context.Context) ([]refItem, error) {
	return s.refList(ctx, `SELECT id, name FROM admin_categories WHERE is_active ORDER BY name`)
}
func (s categoryService) refAgeBands(ctx context.Context) ([]refItem, error) {
	return s.refList(ctx, `SELECT id, label FROM admin_age_bands WHERE is_active ORDER BY min_age`)
}
func (s categoryService) refJudges(ctx context.Context) ([]refItem, error) {
	return s.refList(ctx, `SELECT id, name || ' — ' || expertise FROM admin_judges WHERE is_verified ORDER BY name`)
}
func (s categoryService) refList(ctx context.Context, q string) ([]refItem, error) {
	rows, err := s.pool.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []refItem{}
	for rows.Next() {
		var it refItem
		if err := rows.Scan(&it.ID, &it.Label); err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func registerCategories(mux *http.ServeMux, pool *pgxpool.Pool, guard func(http.Handler) http.Handler) {
	svc := categoryService{pool}
	mux.Handle("GET /admin/event/events/{id}/categories", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.FromContext(r.Context())
		data, err := svc.list(r.Context(), id.AdminID, r.PathValue("id"))
		respond(w, data, err)
	})))
	mux.Handle("POST /admin/event/events/{id}/categories", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.FromContext(r.Context())
		var req addCategoryRequest
		if err := httpx.Decode(r, &req); err != nil {
			httpx.Error(w, err)
			return
		}
		respondCreated(w, map[string]bool{"added": true}, svc.add(r.Context(), id.AdminID, r.PathValue("id"), req))
	})))
	mux.Handle("PATCH /admin/event/categories/{ecId}", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.FromContext(r.Context())
		var req CategoryEdit
		if err := httpx.Decode(r, &req); err != nil {
			httpx.Error(w, err)
			return
		}
		respond(w, map[string]bool{"updated": true}, svc.update(r.Context(), id.AdminID, r.PathValue("ecId"), req))
	})))
	mux.Handle("DELETE /admin/event/categories/{ecId}", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		id, _ := auth.FromContext(r.Context())
		respond(w, map[string]bool{"deleted": true}, svc.remove(r.Context(), id.AdminID, r.PathValue("ecId")))
	})))
	mux.Handle("GET /admin/event/ref/categories", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := svc.refCategories(r.Context())
		respond(w, data, err)
	})))
	mux.Handle("GET /admin/event/ref/age-bands", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := svc.refAgeBands(r.Context())
		respond(w, data, err)
	})))
	mux.Handle("GET /admin/event/ref/judges", guard(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := svc.refJudges(r.Context())
		respond(w, data, err)
	})))
}
