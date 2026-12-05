package razorpay

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
)

type Settlement func(ctx context.Context, orderID, paymentID string) (found bool, err error)

// Webhook authenticates the original request bytes before dispatching a capture.
// A transient settlement error asks Razorpay to retry. An order owned by another
// application on this merchant account is safe to acknowledge.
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
