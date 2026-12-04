// Package firebase verifies Firebase phone sign-in proofs without service-account credentials.
package firebase

import (
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

const certificatesURL = "https://www.googleapis.com/robot/v1/metadata/x509/securetoken@system.gserviceaccount.com"

type Verifier struct {
	projectID string
	client    *http.Client

	mu      sync.Mutex
	keys    map[string]*rsa.PublicKey
	expires time.Time
}

func NewVerifier(projectID string) *Verifier {
	return &Verifier{projectID: projectID, client: &http.Client{Timeout: 5 * time.Second}}
}

type phoneClaims struct {
	jwt.RegisteredClaims
	AuthTime *jwt.NumericDate `json:"auth_time"`
	Phone    string           `json:"phone_number"`
	Firebase struct {
		Provider string `json:"sign_in_provider"`
	} `json:"firebase"`
}

// VerifyPhone verifies the Firebase signature, project, and recent phone sign-in.
func (v *Verifier) VerifyPhone(ctx context.Context, rawToken, phone string) error {
	if rawToken == "" || len(rawToken) > 8192 {
		return errors.New("invalid Firebase token length")
	}
	claims := &phoneClaims{}
	now := time.Now()
	_, err := jwt.ParseWithClaims(rawToken, claims, func(token *jwt.Token) (any, error) {
		id, _ := token.Header["kid"].(string)
		if id == "" {
			return nil, errors.New("missing Firebase key ID")
		}
		return v.key(ctx, id)
	}, jwt.WithValidMethods([]string{"RS256"}), jwt.WithAudience(v.projectID),
		jwt.WithIssuer("https://securetoken.google.com/"+v.projectID), jwt.WithExpirationRequired(),
		jwt.WithIssuedAt(), jwt.WithTimeFunc(func() time.Time { return now }))
	if err != nil {
		return err
	}
	if claims.Subject == "" || len(claims.Subject) > 128 || claims.IssuedAt == nil ||
		claims.AuthTime == nil || claims.AuthTime.After(now) || now.Sub(claims.AuthTime.Time) > 5*time.Minute ||
		claims.Phone != phone || claims.Firebase.Provider != "phone" {
		return errors.New("Firebase token does not prove a recent sign-in for this phone")
	}
	return nil
}

func (v *Verifier) key(ctx context.Context, id string) (*rsa.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()

	if !time.Now().Before(v.expires) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, certificatesURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := v.client.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("Firebase certificates returned HTTP %d", resp.StatusCode)
		}
		var certificates map[string]string
		if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&certificates); err != nil {
			return nil, err
		}
		keys := make(map[string]*rsa.PublicKey, len(certificates))
		for kid, certificate := range certificates {
			key, err := jwt.ParseRSAPublicKeyFromPEM([]byte(certificate))
			if err != nil {
				return nil, err
			}
			keys[kid] = key
		}
		v.keys = keys
		v.expires = time.Now()
		for _, directive := range strings.Split(resp.Header.Get("Cache-Control"), ",") {
			if age, ok := strings.CutPrefix(strings.TrimSpace(directive), "max-age="); ok {
				seconds, err := strconv.Atoi(age)
				if err == nil && seconds > 0 {
					v.expires = v.expires.Add(time.Duration(seconds) * time.Second)
				}
				break
			}
		}
	}

	if key := v.keys[id]; key != nil {
		return key, nil
	}
	return nil, errors.New("unknown Firebase key ID")
}
