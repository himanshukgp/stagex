// Package payments creates and settles registration payment orders.
package payments

import (
	"time"

	"github.com/iig/stagex/backend/internal/platform/razorpay"
)

const (
	maxAttempts = 3
	holdWindow  = 30 * time.Minute
)

type Order struct {
	OrderRef    string  `json:"orderRef"`
	Amount      float64 `json:"amount"`
	AmountPaise int64   `json:"amountPaise"`
	Currency    string  `json:"currency"`
	Attempt     int     `json:"attempt"`
	Provider    string  `json:"provider"`
	KeyID       string  `json:"keyId,omitempty"`
	// Mode is "test" or "live" for a Razorpay order. The browser refuses to
	// open Checkout unless KeyID carries the matching rzp_<mode>_ prefix.
	Mode string `json:"mode,omitempty"`
}

type ConfirmResult struct {
	Status         string `json:"status"`
	Attempt        int    `json:"attempt"`
	AttemptsLeft   int    `json:"attemptsLeft"`
	RegistrationID string `json:"registrationId"`
}

type createOrderRequest struct {
	RegistrationID string `json:"registrationId"`
}

type confirmRequest struct {
	RegistrationID string `json:"registrationId"`
	Success        bool   `json:"success"`
}

type verifyRequest struct {
	RegistrationID string `json:"registrationId"`
	razorpay.Proof
}
