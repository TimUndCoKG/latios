package handler

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/timsgarage/tapu/sdk/go/oidc"
	"github.com/timsgarage/tapu/sdk/go/tapujwt"
)

func setupTestIssuer(t *testing.T) (issuer string, priv ed25519.PrivateKey) {
	t.Helper()

	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]any{
			"keys": []map[string]string{{
				"kty": "OKP",
				"crv": "Ed25519",
				"use": "sig",
				"alg": "EdDSA",
				"kid": "test-key",
				"x":   base64.RawURLEncoding.EncodeToString(pub),
			}},
		})
	}))
	t.Cleanup(server.Close)

	oldCfg := tapuCfg
	oldClient := oidcClient
	t.Cleanup(func() {
		tapuCfg = oldCfg
		oidcClient = oldClient
	})

	tapuCfg = tapuConfig{
		Mode:      AuthModeTapu,
		IssuerURL: server.URL,
		ClientID:  "test-client",
		Audience:  "latios",
	}
	client, err := oidc.NewClient(oidc.Config{
		IssuerURL:   server.URL,
		ClientID:    "test-client",
		Audience:    "latios",
		RedirectURI: server.URL + "/cb",
		HTTPClient:  server.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	oidcClient = client
	return server.URL, priv
}

func signToken(t *testing.T, priv ed25519.PrivateKey, issuer, audience string, expires time.Time) string {
	t.Helper()
	claims := &tapujwt.Claims{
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

func TestVerifyLegacyTokenLocalMode(t *testing.T) {
	oldCfg := tapuCfg
	oldKey := jwtKey
	t.Cleanup(func() { tapuCfg = oldCfg; jwtKey = oldKey })
	tapuCfg = tapuConfig{Mode: AuthModeLocal}
	jwtKey = []byte("test-secret-key-0123456789abcdef")

	claims := &legacyClaims{
		Username:         "admin",
		RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))},
	}
	raw, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(jwtKey)
	if err != nil {
		t.Fatal(err)
	}

	got, err := verifyLegacyToken(raw)
	if err != nil {
		t.Fatalf("expected valid legacy token, got: %v", err)
	}
	if got.Username != "admin" {
		t.Fatalf("unexpected username: %s", got.Username)
	}

	if _, err := verifyLegacyToken(raw + "tampered"); err == nil {
		t.Fatal("expected error for tampered token")
	}
}

func TestAuthModeDefaultsToLocal(t *testing.T) {
	oldCfg := tapuCfg
	t.Cleanup(func() { tapuCfg = oldCfg })

	// no TAPU_ISSUER_URL, no dev mode -> local
	tapuCfg = tapuConfig{}
	loadTapuConfigFromEnv(t, map[string]string{})
	if tapuCfg.Mode != AuthModeLocal {
		t.Fatalf("expected local mode, got %q", tapuCfg.Mode)
	}

	// fully configured -> tapu mode
	loadTapuConfigFromEnv(t, map[string]string{
		"TAPU_ISSUER_URL": "https://auth.example.com",
		"TAPU_CLIENT_ID":  "latios",
		"TAPU_AUDIENCE":   "latios",
	})
	if tapuCfg.Mode != AuthModeTapu {
		t.Fatalf("expected tapu mode, got %q", tapuCfg.Mode)
	}
}

// loadTapuConfigFromEnv runs loadTapuConfig with a controlled environment.
// It recovers from the log.Fatal on invalid partial config.
func loadTapuConfigFromEnv(t *testing.T, env map[string]string) {
	t.Helper()
	for _, k := range []string{"TAPU_ISSUER_URL", "TAPU_CLIENT_ID", "TAPU_AUDIENCE", "TAPU_DEV_MODE", "TAPU_CLIENT_SECRET", "TAPU_REDIRECT_URI", "ENVIRONMENT", "DOMAIN"} {
		t.Setenv(k, "")
	}
	for k, v := range env {
		t.Setenv(k, v)
	}
	loadTapuConfig()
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

// A session token generated by the pre-tapu (local) login must still be
// accepted when latios runs in local mode.
func TestPriorLocalLoginTokenStillAccepted(t *testing.T) {
	oldCfg := tapuCfg
	oldKey := jwtKey
	t.Cleanup(func() { tapuCfg = oldCfg; jwtKey = oldKey })
	tapuCfg = tapuConfig{Mode: AuthModeLocal}
	jwtKey = []byte("prior-secret-key-0123456789abcdef")

	// Simulate a token minted by the old login (24h HS256 cookie).
	raw, err := generateLegacyToken("admin")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodGet, "/latios/", nil)
	req.AddCookie(&http.Cookie{Name: authCookieName, Value: raw})

	claims, err := verifyTokenStd(req, bearerOrCookieToken(req))
	if err != nil {
		t.Fatalf("prior local login token rejected: %v", err)
	}
	lc, ok := claims.(*legacyClaims)
	if !ok || lc.Username != "admin" {
		t.Fatalf("unexpected claims: %#v", claims)
	}
}

// In tapu mode, the legacy login endpoint must redirect into the OIDC flow.
func TestLoginHandlerTapuModeRedirectsToOIDC(t *testing.T) {
	oldCfg := tapuCfg
	t.Cleanup(func() { tapuCfg = oldCfg })
	tapuCfg = tapuConfig{Mode: AuthModeTapu}

	req := httptest.NewRequest(http.MethodPost, "/latios-api/login?redirect=/latios/", nil)
	w := httptest.NewRecorder()
	LoginHandler(w, req)

	if w.Code != http.StatusFound {
		t.Fatalf("expected 302, got %d", w.Code)
	}
	loc := w.Header().Get("Location")
	if !strings.HasPrefix(loc, "/latios-api/auth/login") {
		t.Fatalf("expected redirect to OIDC login, got %q", loc)
	}
}

// In local mode, the legacy login endpoint still serves password login
// (GET is rejected before any DB access).
func TestLoginHandlerLocalModeRejectsGet(t *testing.T) {
	oldCfg := tapuCfg
	t.Cleanup(func() { tapuCfg = oldCfg })
	tapuCfg = tapuConfig{Mode: AuthModeLocal}

	req := httptest.NewRequest(http.MethodGet, "/latios-api/login", nil)
	w := httptest.NewRecorder()
	LoginHandler(w, req)

	if w.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", w.Code)
	}
}
