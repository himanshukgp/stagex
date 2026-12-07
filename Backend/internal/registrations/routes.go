package registrations

import "net/http"

// RegisterRoutes wires the registration endpoint (protected).
func RegisterRoutes(mux *http.ServeMux, c *Controller, protect func(http.Handler) http.Handler) {
	mux.Handle("POST /api/registrations", protect(http.HandlerFunc(c.Create)))
	mux.Handle("POST /api/registrations/quote", protect(http.HandlerFunc(c.Quote)))
	mux.Handle("DELETE /api/registrations/{id}", protect(http.HandlerFunc(c.Discard)))
	mux.Handle("POST /api/registrations/{id}/cancel", protect(http.HandlerFunc(c.Cancel)))
	mux.Handle("GET /api/registrations/cancellation-reasons", protect(http.HandlerFunc(c.CancellationReasons)))
}
