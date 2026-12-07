package razorpay

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/iig/stagex/backend/internal/platform/httpx"
)

type Settlement func(ctx context.Context, orderID, paymentID string) (found bool, err error)

// Webhook authenticates the original request bytes before dispatching a capture.
//
// The response code is a retry instruction to Razorpay, which redelivers a
// non-2xx event for 24 hours and then DISABLES the webhook:
//   - a transient settlement error (database, gateway, 5xx) returns 503 so the
//     event is redelivered;
//   - a permanent outcome (a 4xx API error, e.g. a capture that does not match
//     its order) is acknowledged with 200, because redelivery cannot change it.
//     Captured money that cannot be fulfilled is recorded by the settler as a
//     payment exception before it returns, so acknowledging loses nothing;
//   - an order owned by another application on this merchant account is
//     acknowledged too.
func Webhook(secret string, settlers ...Settlement) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
		if err != nil || !signatureOK(secret, raw, r.Header.Get("X-Razorpay-Signature")) {
			http.Error(w, "invalid webhook", http.StatusBadRequest)
			return
		}
		var event struct {
			Event   string `json:"event"`
			Payload struct {
				Payment struct {
					Entity struct {
						ID      string `json:"id"`
						OrderID string `json:"order_id"`
					} `json:"entity"`
				} `json:"payment"`
			} `json:"payload"`
		}
		if err = json.Unmarshal(raw, &event); err != nil || event.Event == "" {
			http.Error(w, "invalid payload", 400)
			return
		}
		if event.Event == "payment.captured" {
			p := event.Payload.Payment.Entity
			if !paymentIDPattern.MatchString(p.ID) {
				http.Error(w, "missing payment ID", 400)
				return
			}
			if p.OrderID != "" {
				for _, settle := range settlers {
					found, err := settle(r.Context(), p.OrderID, p.ID)
					var apiErr *httpx.APIError
					if err != nil && errors.As(err, &apiErr) && apiErr.Status < 500 {
						slog.Warn("payment.captured not applied", "order", p.OrderID, "payment", p.ID, "code", apiErr.Code, "reason", apiErr.Message)
						break
					}
					if err != nil {
						http.Error(w, "settlement pending", http.StatusServiceUnavailable)
						return
					}
					if found {
						break
					}
				}
			}
		}
		w.WriteHeader(http.StatusOK)
	})
}
