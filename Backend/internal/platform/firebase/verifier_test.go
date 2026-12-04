package firebase

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestVerifyPhone(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	verifier := NewVerifier("stagex-test")
	verifier.keys = map[string]*rsa.PublicKey{"test-key": &key.PublicKey}
	verifier.expires = now.Add(time.Hour)
	const phone = "+919876543210"
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{name: "valid"},
		{name: "wrong phone", field: "phone_number", value: "+919876543211"},
		{name: "wrong project", field: "aud", value: "other-project"},
		{name: "wrong issuer", field: "iss", value: "https://securetoken.google.com/other-project"},
		{name: "wrong provider", field: "firebase", value: map[string]string{"sign_in_provider": "password"}},
		{name: "stale sign-in", field: "auth_time", value: now.Add(-6 * time.Minute).Unix()},
		{name: "expired token", field: "exp", value: now.Add(-time.Second).Unix()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			claims := jwt.MapClaims{
				"sub": "firebase-user", "iss": "https://securetoken.google.com/stagex-test", "aud": "stagex-test",
				"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(), "auth_time": now.Unix(),
				"phone_number": phone, "firebase": map[string]string{"sign_in_provider": "phone"},
			}
			if tc.field != "" {
				claims[tc.field] = tc.value
			}
			token := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
			token.Header["kid"] = "test-key"
			signed, err := token.SignedString(key)
			if err != nil {
				t.Fatal(err)
			}
			if err := verifier.VerifyPhone(context.Background(), signed, phone); (err != nil) != (tc.field != "") {
				t.Fatalf("unexpected verification result: %v", err)
			}
		})
	}
}
