package handler

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func setupTestIssuer(t *testing.T) (issuer string, priv ed25519.PrivateKey) {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(jwksDocument{
			Keys: []struct {
				KeyType string `json:"kty"`
				Curve   string `json:"crv"`
				KeyID   string `json:"kid"`
				X       string `json:"x"`
			}{
				{
					KeyType: "OKP",
					Curve:   "Ed25519",
					KeyID:   "test-key",
					X:       base64.RawURLEncoding.EncodeToString(pub),
				},
			},
		})
	}))
	t.Cleanup(server.Close)

	oldCfg := tapuCfg
	oldKeys := tapuKeys
	t.Cleanup(func() {
		tapuCfg = oldCfg
		tapuKeys = oldKeys
	})

	tapuCfg = tapuConfig{
		IssuerURL: server.URL,
		ClientID:  "test-client",
		Audience:  "latios",
	}
	tapuKeys = &tapuKeySet{
		jwksURL:    server.URL + "/.well-known/jwks.json",
		httpClient: server.Client(),
		keys:       map[string]ed25519.PublicKey{},
		refreshTTL: time.Minute,
	}
	return server.URL, priv
}

func signToken(t *testing.T, priv ed25519.PrivateKey, issuer, audience string, expires time.Time) string {
	t.Helper()
	claims := &tapuClaims{
		RegisteredClaims: jwt.RegisteredClaims{
			Issuer:    issuer,
			Subject:   "user-1",
			Audience:  jwt.ClaimStrings{audience},
			ExpiresAt: jwt.NewNumericDate(expires),
			IssuedAt:  jwt.NewNumericDate(time.Now()),
		},
		TokenType: "access_token",
		Username:  "alice",
		Scope:     "openid profile",
	}
	token := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims)
	token.Header["kid"] = "test-key"
	signed, err := token.SignedString(priv)
	if err != nil {
		t.Fatal(err)
	}
	return signed
}

func TestVerifyTapuTokenValid(t *testing.T) {
	issuer, priv := setupTestIssuer(t)
	raw := signToken(t, priv, issuer, "latios", time.Now().Add(time.Hour))

	claims, err := verifyTapuToken(context.Background(), raw)
	if err != nil {
		t.Fatalf("expected valid token, got error: %v", err)
	}
	if claims.Subject != "user-1" || claims.Username != "alice" {
		t.Fatalf("unexpected claims: %+v", claims)
	}
}

func TestVerifyTapuTokenWrongAudience(t *testing.T) {
	issuer, priv := setupTestIssuer(t)
	raw := signToken(t, priv, issuer, "other-service", time.Now().Add(time.Hour))

	if _, err := verifyTapuToken(context.Background(), raw); err == nil {
		t.Fatal("expected audience mismatch error")
	}
}

func TestVerifyTapuTokenExpired(t *testing.T) {
	issuer, priv := setupTestIssuer(t)
	raw := signToken(t, priv, issuer, "latios", time.Now().Add(-time.Hour))

	if _, err := verifyTapuToken(context.Background(), raw); err == nil {
		t.Fatal("expected expiry error")
	}
}

func TestVerifyTapuTokenWrongIssuer(t *testing.T) {
	_, priv := setupTestIssuer(t)
	raw := signToken(t, priv, "https://evil.example.com", "latios", time.Now().Add(time.Hour))

	if _, err := verifyTapuToken(context.Background(), raw); err == nil {
		t.Fatal("expected issuer mismatch error")
	}
}

func TestVerifyTapuTokenEmpty(t *testing.T) {
	setupTestIssuer(t)
	if _, err := verifyTapuToken(context.Background(), ""); err == nil {
		t.Fatal("expected error for empty token")
	}
}

func TestVerifyTapuTokenDevMode(t *testing.T) {
	oldCfg := tapuCfg
	t.Cleanup(func() { tapuCfg = oldCfg })
	tapuCfg = tapuConfig{DevMode: true, Audience: "latios"}

	claims, err := verifyTapuToken(context.Background(), "anything")
	if err != nil {
		t.Fatalf("dev mode should accept any token: %v", err)
	}
	if claims.Issuer != "tapu-dev.local" || claims.Username != "dev-user" {
		t.Fatalf("unexpected dev claims: %+v", claims)
	}
}

func TestSanitizeRedirect(t *testing.T) {
	cases := map[string]string{
		"":                  "/latios/",
		"/latios/":          "/latios/",
		"/latios/add-route": "/latios/add-route",
		"https://evil.com":  "/latios/",
		"//evil.com":        "/latios/",
		"javascript:x":      "/latios/",
	}
	for in, want := range cases {
		if got := sanitizeRedirect(in); got != want {
			t.Errorf("sanitizeRedirect(%q) = %q, want %q", in, got, want)
		}
	}
}
