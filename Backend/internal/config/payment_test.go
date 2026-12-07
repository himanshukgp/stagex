package config

import (
	"strings"
	"testing"
)

func razorpayEnv(t *testing.T, mode, key, appEnv string) {
	t.Helper()
	t.Setenv("APP_ENV", appEnv)
	t.Setenv("PAYMENT_PROVIDER", "razorpay")
	t.Setenv("RAZORPAY_MODE", mode)
	t.Setenv("RAZORPAY_KEY_ID", key)
	t.Setenv("RAZORPAY_KEY_SECRET", "fixture-secret")
	t.Setenv("RAZORPAY_WEBHOOK_SECRET", "other-fixture")
	t.Setenv("PAYMENT_COLLECTIONS", "")
}

func TestRazorpayTestModeConfiguration(t *testing.T) {
	razorpayEnv(t, "test", "rzp_test_fixture", "development")
	if err := Load().Validate(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ k, v string }{
		{"RAZORPAY_KEY_ID", "rzp_live_fixture"}, // live key under test mode
		{"RAZORPAY_KEY_ID", "rzp_test_"},
		{"RAZORPAY_MODE", ""}, // the mode must be explicit
		{"RAZORPAY_MODE", "sandbox"},
		{"RAZORPAY_KEY_SECRET", ""},
		{"RAZORPAY_WEBHOOK_SECRET", ""},
		{"PAYMENT_PROVIDER", "typo"},
		{"PAYMENT_COLLECTIONS", "maybe"},
	} {
		t.Run(tc.k+"="+tc.v, func(t *testing.T) {
			t.Setenv(tc.k, tc.v)
			err := Load().Validate()
			if err == nil {
				t.Fatalf("accepted invalid %s", tc.k)
			}
			if strings.Contains(err.Error(), "fixture-secret") || strings.Contains(err.Error(), "other-fixture") {
				t.Fatalf("error leaks a secret: %v", err)
			}
		})
	}
}

func TestRazorpayLiveModeConfiguration(t *testing.T) {
	razorpayEnv(t, "live", "rzp_live_fixture", "production")
	t.Setenv("JWT_SECRET", "prod-jwt")
	t.Setenv("AADHAAR_KEY", "prod-aadhaar")
	if err := Load().Validate(); err != nil {
		t.Fatal(err)
	}
	t.Run("test key under live mode", func(t *testing.T) {
		t.Setenv("RAZORPAY_KEY_ID", "rzp_test_fixture")
		if Load().Validate() == nil {
			t.Fatal("accepted mismatched key")
		}
	})
	t.Run("live outside production", func(t *testing.T) {
		t.Setenv("APP_ENV", "staging")
		if Load().Validate() == nil {
			t.Fatal("accepted live keys outside production")
		}
	})
}

func TestCollectionsAreClosedByDefault(t *testing.T) {
	razorpayEnv(t, "test", "rzp_test_fixture", "development")
	if c := Load(); c.CollectionsOpen() {
		t.Fatal("collections open without PAYMENT_COLLECTIONS=open")
	}
	t.Setenv("PAYMENT_COLLECTIONS", "open")
	if c := Load(); !c.CollectionsOpen() || c.Validate() != nil {
		t.Fatal("PAYMENT_COLLECTIONS=open did not open collections")
	}
}

// A production server must never let the browser declare a mock payment paid.
func TestMockPaymentsCannotOpenInProduction(t *testing.T) {
	t.Setenv("APP_ENV", "production")
	t.Setenv("JWT_SECRET", "prod-jwt")
	t.Setenv("AADHAAR_KEY", "prod-aadhaar")
	t.Setenv("PAYMENT_PROVIDER", "mock")
	t.Setenv("PAYMENT_COLLECTIONS", "closed")
	if err := Load().Validate(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PAYMENT_COLLECTIONS", "open")
	if Load().Validate() == nil {
		t.Fatal("accepted open mock collections in production")
	}
}
