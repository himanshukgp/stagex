package config

import "testing"

func TestRazorpayTestModeConfiguration(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PAYMENT_PROVIDER", "razorpay")
	t.Setenv("RAZORPAY_KEY_ID", "rzp_test_fixture")
	t.Setenv("RAZORPAY_KEY_SECRET", "fixture")
	t.Setenv("RAZORPAY_WEBHOOK_SECRET", "other-fixture")
	if err := Load().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ k, v string }{{"RAZORPAY_KEY_ID", "rzp_live_fixture"}, {"RAZORPAY_KEY_SECRET", ""}, {"RAZORPAY_WEBHOOK_SECRET", ""}, {"PAYMENT_PROVIDER", "typo"}} {
		t.Run(tc.k, func(t *testing.T) {
			t.Setenv(tc.k, tc.v)
			if err := Load().Validate(); err == nil {
				t.Fatalf("accepted invalid %s", tc.k)
			}
		})
	}
}
