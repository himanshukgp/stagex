package payments

import (
	"net/http"

	platauth "github.com/iig/stagex/backend/internal/platform/auth"
	"github.com/iig/stagex/backend/internal/platform/httpx"
)

// Controller adapts HTTP to the payments Service.
type Controller struct {
	svc *Service
}

// NewController builds a payments Controller.
func NewController(svc *Service) *Controller {
	return &Controller{svc: svc}
}

// CreateOrder handles POST /api/payments/order.
func (c *Controller) CreateOrder(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	var req createOrderRequest
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Error(w, err)
		return
	}
	order, err := c.svc.CreateOrder(r.Context(), id.AccountID, req.RegistrationID)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusCreated, order)
}

// Confirm handles simulated payments in development mode.
func (c *Controller) Confirm(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	var req confirmRequest
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Error(w, err)
		return
	}
	res, err := c.svc.Confirm(r.Context(), id.AccountID, req.RegistrationID, req.Success)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}

// Verify handles the authenticated checkout callback.
func (c *Controller) Verify(w http.ResponseWriter, r *http.Request) {
	id, _ := platauth.FromContext(r.Context())
	var req verifyRequest
	if err := httpx.Decode(r, &req); err != nil {
		httpx.Error(w, err)
		return
	}
	res, err := c.svc.Verify(r.Context(), id.AccountID, req.RegistrationID, req.Proof)
	if err != nil {
		httpx.Error(w, err)
		return
	}
	httpx.JSON(w, http.StatusOK, res)
}
