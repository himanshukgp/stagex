// Package razorpay connects the participant checkouts to one merchant account.
package razorpay

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/iig/stagex/backend/internal/platform/httpx"
)

type Client struct {
	keyID, secret string
	http          *http.Client
}

func NewClient(keyID, keySecret string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	}
	return &Client{keyID: keyID, secret: keySecret, http: httpClient}
}
func (c *Client) KeyID() string { return c.keyID }

type Proof struct {
	OrderID   string `json:"razorpayOrderId"`
	PaymentID string `json:"razorpayPaymentId"`
	Signature string `json:"razorpaySignature"`
}

// Paise converts a PostgreSQL NUMERIC(12,2) total into the gateway's units.
func Paise(rupees float64) (int64, error) {
	if math.IsNaN(rupees) || math.IsInf(rupees, 0) || rupees < 0 || rupees > 9999999999.99 {
		return 0, errors.New("invalid purchase amount")
	}
	return int64(math.Round(rupees * 100)), nil
}

var paymentIDPattern = regexp.MustCompile(`^pay_[A-Za-z0-9_]+$`)
var orderIDPattern = regexp.MustCompile(`^order_[A-Za-z0-9_]+$`)

func signatureOK(secret string, data []byte, signature string) bool {
	if secret == "" || len(signature) != sha256.Size*2 {
		return false
	}
	got, err := hex.DecodeString(signature)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(data)
	return hmac.Equal(mac.Sum(nil), got)
}
func (c *Client) VerifyCheckout(orderID string, p Proof) bool {
	return orderID == p.OrderID && orderIDPattern.MatchString(orderID) && paymentIDPattern.MatchString(p.PaymentID) && signatureOK(c.secret, []byte(orderID+"|"+p.PaymentID), p.Signature)
}
func (c *Client) request(ctx context.Context, method, path string, body io.Reader, out any) error {
	req, err := http.NewRequestWithContext(ctx, method, "https://api.razorpay.com/v1/"+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.keyID, c.secret)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("contact Razorpay: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Razorpay returned HTTP %d", resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

type order struct {
	Status   string `json:"status,omitempty"`
	ID       string `json:"id,omitempty"`
	Amount   int64  `json:"amount"`
	Currency string `json:"currency"`
	Receipt  string `json:"receipt,omitempty"`
}

func (c *Client) CreateOrder(ctx context.Context, amountPaise int64, receipt string) (string, error) {
	if amountPaise < 100 || receipt == "" || len(receipt) > 40 {
		return "", errors.New("invalid INR order amount or receipt")
	}
	payload, err := json.Marshal(order{Amount: amountPaise, Currency: "INR", Receipt: receipt})
	if err != nil {
		return "", err
	}
	var response order
	if err = c.request(ctx, http.MethodPost, "orders", bytes.NewReader(payload), &response); err != nil {
		// The provider may have created the order before the response or local commit
		// was lost. One exact, unpaid match can safely be handed back to this checkout.
		var matches struct {
			Items []order `json:"items"`
		}
		path := "orders?count=2&receipt=" + url.QueryEscape(receipt)
		if ctx.Err() != nil || c.request(ctx, http.MethodGet, path, nil, &matches) != nil || len(matches.Items) != 1 {
			return "", err
		}
		response = matches.Items[0]
		if response.Receipt != receipt || response.Status != "created" {
			return "", err
		}
	}
	if !orderIDPattern.MatchString(response.ID) || response.Currency != "INR" || response.Amount != amountPaise {
		return "", errors.New("Razorpay returned an inconsistent order")
	}
	return response.ID, nil
}

// Captured outcomes the services must tell apart. Any other error from
// Captured is transport trouble and is worth retrying.
var (
	// ErrNotCaptured: the payment belongs to the order but has not been captured
	// yet (for example it is still authorized). Retry later; the payment.captured
	// webhook settles it when the money lands.
	ErrNotCaptured = errors.New("payment is not captured yet")
	// ErrPaymentMismatch: the payment is not a full, unrefunded INR capture of
	// this order. Retrying cannot change that.
	ErrPaymentMismatch = errors.New("payment capture does not match the expected INR order")
)

// Captured confirms with the Payments API that paymentID is a full INR capture
// of orderID for exactly amountPaise. It returns nil, ErrNotCaptured,
// ErrPaymentMismatch or a transport error.
func (c *Client) Captured(ctx context.Context, orderID, paymentID string, amountPaise int64) error {
	if !orderIDPattern.MatchString(orderID) || !paymentIDPattern.MatchString(paymentID) || amountPaise < 100 {
		return ErrPaymentMismatch
	}
	var p struct {
		ID             string `json:"id"`
		OrderID        string `json:"order_id"`
		Status         string `json:"status"`
		Captured       bool   `json:"captured"`
		Currency       string `json:"currency"`
		Amount         int64  `json:"amount"`
		AmountRefunded int64  `json:"amount_refunded"`
	}
	if err := c.request(ctx, http.MethodGet, "payments/"+paymentID, nil, &p); err != nil {
		return err
	}
	if p.ID != paymentID || p.OrderID != orderID || p.Currency != "INR" || p.Amount != amountPaise || p.AmountRefunded != 0 {
		return ErrPaymentMismatch
	}
	switch {
	case p.Status == "captured" && p.Captured:
		return nil
	case p.Status == "created" || p.Status == "authorized":
		return ErrNotCaptured
	default: // failed or refunded
		return ErrPaymentMismatch
	}
}

// SettlementError turns a Captured failure into the API error a checkout
// callback returns. The status code also tells the webhook handler whether
// Razorpay should redeliver (5xx) or the outcome is final (4xx).
func SettlementError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrNotCaptured):
		return httpx.NewError(http.StatusConflict, "payment_pending",
			"Your payment is still being confirmed. You will not be charged twice; "+
				"this purchase completes automatically once the payment is captured.")
	case errors.Is(err, ErrPaymentMismatch):
		return httpx.NewError(http.StatusBadRequest, "payment_mismatch",
			"This payment does not match the order it was made against.")
	default:
		return httpx.NewError(http.StatusBadGateway, "gateway_unavailable",
			"Could not reach the payment gateway to confirm this payment. Please retry.")
	}
}
