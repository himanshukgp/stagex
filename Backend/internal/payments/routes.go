package payments

import (
	"net/http"

	"github.com/iig/stagex/backend/internal/platform/httpx"
)

// RegisterRoutes wires the payment endpoints. Ordering, verifying and the mock
// confirmation are protected; the collections status is public so signed-out
// visitors see whether sales are open.
func RegisterRoutes(mux *http.ServeMux, c *Controller, protect func(http.Handler) http.Handler) {
	mux.Handle("POST /api/payments/order", protect(http.HandlerFunc(c.CreateOrder)))
	mux.Handle("POST /api/payments/verify", protect(http.HandlerFunc(c.Verify)))
	mux.Handle("POST /api/payments/confirm", protect(http.HandlerFunc(c.Confirm)))
	mux.HandleFunc("GET /api/payments/status", func(w http.ResponseWriter, r *http.Request) {
		httpx.JSON(w, http.StatusOK, c.svc.SalesStatus())
	})
}
