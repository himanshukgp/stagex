package registrations

import (
	"net/http"

	platauth "github.com/iig/stagex/backend/internal/platform/auth"
	"github.com/iig/stagex/backend/internal/platform/httpx"
)

// Controller adapts HTTP to the registrations Service.
type Controller struct {
	svc *Service
}

// NewController builds a registrations Controller.
func NewController(svc *Service) *Controller {
	return &Controller{svc: svc}
}

// Create handles POST /api/registrations.
func (c *Controller) Create(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	var req createRequest
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Error(w, err)
		return
	}
	reg, err := c.svc.Create(r.Context(), id.AccountID, req)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, reg)
}

// Discard handles DELETE /api/registrations/{id}: abandon an unpaid draft.
func (c *Controller) Discard(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	regID := r.PathValue("id")
	status, err := c.svc.Discard(r.Context(), id.AccountID, regID)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, map[string]string{"id": regID, "status": status})
}

// Cancel handles POST /api/registrations/{id}/cancel: cancel a paid
// registration, with a reason, and record the refund owed.
func (c *Controller) Cancel(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	var req CancelRequest
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Error(w, err)
		return
	}
	out, err := c.svc.Cancel(r.Context(), id.AccountID, r.PathValue("id"), req)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, out)
}

// CancellationReasons handles GET /api/registrations/cancellation-reasons.
func (c *Controller) CancellationReasons(w http.ResponseWriter, _ *http.Request) {
	out := make([]map[string]string, 0, len(CancellationReasons))
	for _, code := range []string{"change_of_plan", "unable_to_attend", "health_or_travel", "duplicate_registration", "other"} {
		out = append(out, map[string]string{"code": code, "label": CancellationReasons[code]})
	}
	httpx.JSON(w, http.StatusOK, out)
}

// Quote handles POST /api/registrations/quote: the priced summary, persisted
// nowhere.
func (c *Controller) Quote(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	var req createRequest
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Error(w, err)
		return
	}
	reg, err := c.svc.Quote(r.Context(), id.AccountID, req)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, reg)
}
