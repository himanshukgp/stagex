package razorpay

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func signForTest(secret, data string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(data))
	return hex.EncodeToString(h.Sum(nil))
}

type roundTrip func(*http.Request) (*http.Response, error)

func (r roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return r(req) }

func TestOrderAndCapturedPayment(t *testing.T) {
	const key, secret = "rzp_test_fixture", "local-fixture"
	client := NewClient(key, secret, &http.Client{Transport: roundTrip(func(req *http.Request) (*http.Response, error) {
		id, s, ok := req.BasicAuth()
		if !ok || id != key || s != secret || req.URL.Host != "api.razorpay.com" {
			t.Fatal("wrong merchant or host")
		}
		var output string
		switch req.URL.Path {
		case "/v1/orders":
			var order struct {
				Amount            int64
				Currency, Receipt string
			}
			if err := json.NewDecoder(req.Body).Decode(&order); err != nil || order.Amount != 200 || order.Currency != "INR" || order.Receipt != "reg1" || req.Method != "POST" {
				t.Fatalf("order: %+v %v", order, err)
			}
			output = `{"id":"order_1","currency":"INR","amount":200}`
		case "/v1/payments/pay_1":
			output = `{"id":"pay_1","order_id":"order_1","captured":true,"status":"captured","amount":200,"currency":"INR"}`
		default:
			t.Fatal(req.URL.Path)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(output)), Header: http.Header{}}, nil
	})})
	ctx := context.Background()
	ref, err := client.CreateOrder(ctx, 200, "reg1")
	if err != nil || ref != "order_1" {
		t.Fatal(ref, err)
	}
	proof := Proof{OrderID: ref, PaymentID: "pay_1", Signature: signForTest(secret, "order_1|pay_1")}
	if !client.VerifyCheckout(ref, proof) || client.VerifyCheckout("order_2", proof) {
		t.Fatal("callback order binding")
	}
	if err := client.Captured(ctx, ref, "pay_1", 200); err != nil {
		t.Fatal(err)
	}
	if err := client.Captured(ctx, ref, "pay_1", 201); err == nil {
		t.Fatal("accepted wrong amount")
	}
	if err := client.Captured(ctx, "order_2", "pay_1", 200); err == nil {
		t.Fatal("accepted wrong order")
	}
}
func TestMoney(t *testing.T) {
	if n, err := Paise(19.99); err != nil || n != 1999 {
		t.Fatal(n, err)
	}
	if _, err := Paise(-2); err == nil {
		t.Fatal("negative amount")
	}
}
func TestWebhookAuthenticatesRawPayloadAndDispatches(t *testing.T) {
	const body = `{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","order_id":"order_1"}}}}`
	calls := 0
	handler := Webhook("webhook-fixture", func(ctx context.Context, o, p string) (bool, error) {
		calls++
		if o != "order_1" || p != "pay_1" {
			t.Fatal(o, p)
		}
		return true, nil
	})
	for _, tc := range []struct {
		sig    string
		status int
	}{{"invalid", 400}, {signForTest("webhook-fixture", body), 200}} {
		req := httptest.NewRequest("POST", "/", strings.NewReader(body))
		req.Header.Set("X-Razorpay-Signature", tc.sig)
		resp := httptest.NewRecorder()
		handler.ServeHTTP(resp, req)
		if resp.Code != tc.status {
			t.Fatal(resp.Code)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
}

func TestRecoverCreatedOrderAfterLostResponse(t *testing.T) {
	client := NewClient("rzp_test_fixture", "fixture", &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Method == "POST" {
			return nil, io.ErrUnexpectedEOF
		}
		if r.URL.Path != "/v1/orders" || r.URL.Query().Get("receipt") != "purchase-1" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"items":[{"id":"order_existing","amount":200,"currency":"INR","receipt":"purchase-1","status":"created"}]}`))}, nil
	})})
	id, err := client.CreateOrder(context.Background(), 200, "purchase-1")
	if err != nil || id != "order_existing" {
		t.Fatal(id, err)
	}
}
