package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/timsalokat/latios_proxy/config"
	"github.com/timsgarage/tapu/sdk/go/oidc"
	"github.com/timsgarage/tapu/sdk/go/tapujwt"
)

// Tapu OIDC integration for Latios.
//
// Login uses the OAuth 2.0 Authorization Code flow with PKCE (S256)
// against a Tapu IAM server. After a successful login the Tapu access
// token is stored in an HttpOnly cookie and every request is verified
// against the Tapu JWKS via the shared sdk/go/tapujwt verifier. When no
// TAPU_ISSUER_URL is set, latios falls back to local password auth.
//
// Required environment variables:
//
//	TAPU_ISSUER_URL   e.g. https://auth.example.com
//	TAPU_CLIENT_ID    OAuth client registered in Tapu
//	TAPU_AUDIENCE     service audience registered in Tapu (e.g. "latios")
//
// Optional:
//
//	TAPU_CLIENT_SECRET   set for a confidential client (Basic auth at the
//	                     token endpoint); leave empty for a public client
//	TAPU_REDIRECT_URI    defaults to https://<DOMAIN>/latios-api/auth/callback
//	TAPU_DEV_MODE        "true" accepts any token locally (never in live mode)

// Auth modes for latios:
//   - "tapu":  OIDC login against a Tapu IAM server (TAPU_ISSUER_URL set)
//   - "local": legacy username/password login with HS256 cookie (no tapu env)
//   - "dev":   TAPU_DEV_MODE=true, accepts any token (local development only)
const (
	AuthModeTapu  = "tapu"
	AuthModeLocal = "local"
	AuthModeDev   = "dev"
)

type tapuConfig struct {
	Mode         string
	IssuerURL    string
	ClientID     string
	ClientSecret string
	Audience     string
	RedirectURI  string
	DevMode      bool
}

var tapuCfg tapuConfig

// LoadTapuConfig initializes the Tapu OIDC settings from the environment.
// Call once at startup.
func LoadTapuConfig() {
	loadTapuConfig()
	if tapuCfg.Mode == AuthModeTapu {
		client, err := oidc.NewClient(oidc.Config{
			IssuerURL:    tapuCfg.IssuerURL,
			ClientID:     tapuCfg.ClientID,
			ClientSecret: tapuCfg.ClientSecret,
			Audience:     tapuCfg.Audience,
			RedirectURI:  tapuCfg.RedirectURI,
			CookieName:   authCookieName,
			HTTPClient:   httpClient,
		})
		if err != nil {
			log.Fatalf("[TAPU] Failed to create OIDC client: %v", err)
		}
		oidcClient = client
	}
}

// AuthMode returns the active authentication mode ("tapu", "local" or "dev").
func AuthMode() string {
	return tapuCfg.Mode
}

func loadTapuConfig() {
	tapuCfg = tapuConfig{
		IssuerURL:    strings.TrimRight(strings.TrimSpace(os.Getenv("TAPU_ISSUER_URL")), "/"),
		ClientID:     strings.TrimSpace(os.Getenv("TAPU_CLIENT_ID")),
		ClientSecret: os.Getenv("TAPU_CLIENT_SECRET"),
		Audience:     strings.TrimSpace(os.Getenv("TAPU_AUDIENCE")),
		RedirectURI:  strings.TrimSpace(os.Getenv("TAPU_REDIRECT_URI")),
		DevMode:      strings.EqualFold(os.Getenv("TAPU_DEV_MODE"), "true"),
	}

	if tapuCfg.RedirectURI == "" {
		scheme := "http"
		if os.Getenv("ENVIRONMENT") == "live" {
			scheme = "https"
		}
		tapuCfg.RedirectURI = fmt.Sprintf("%s://%s/latios-api/auth/callback", scheme, config.GetDomain())
	}

	if tapuCfg.DevMode {
		if os.Getenv("ENVIRONMENT") == "live" {
			log.Fatal("[TAPU] TAPU_DEV_MODE must never be enabled when ENVIRONMENT=live")
		}
		tapuCfg.Mode = AuthModeDev
		log.Println("[TAPU] DEV MODE enabled — any token is accepted. Local development only!")
		return
	}

	if tapuCfg.IssuerURL == "" {
		// No tapu configured: fall back to local username/password auth so
		// latios stays fully usable without a Tapu instance.
		tapuCfg.Mode = AuthModeLocal
		log.Println("[AUTH] TAPU_ISSUER_URL not set — using local username/password auth (standalone mode)")
		return
	}

	if tapuCfg.ClientID == "" || tapuCfg.Audience == "" {
		log.Fatal("[TAPU] TAPU_ISSUER_URL is set but TAPU_CLIENT_ID and/or TAPU_AUDIENCE are missing")
	}

	tapuCfg.Mode = AuthModeTapu
	log.Printf("[TAPU] Configured issuer=%s client=%s audience=%s redirect=%s",
		tapuCfg.IssuerURL, tapuCfg.ClientID, tapuCfg.Audience, tapuCfg.RedirectURI)
}

// --- Token verification (shared github.com/timsgarage/tapu/sdk/go/tapujwt) ---

var httpClient = &http.Client{Timeout: 10 * time.Second}

// verifyTapuToken validates a raw Tapu access token via the shared tapujwt
// verifier (JWKS + EdDSA + issuer/audience checks). In dev mode any
// non-empty token is accepted.
func verifyTapuToken(ctx context.Context, rawToken string) (*tapujwt.Claims, error) {
	if rawToken == "" {
		return nil, fmt.Errorf("missing token")
	}

	if tapuCfg.DevMode {
		return &tapujwt.Claims{
			RegisteredClaims: jwt.RegisteredClaims{
				Issuer:    "tapu-dev.local",
				Subject:   "00000000-0000-0000-0000-000000000001",
				Audience:  jwt.ClaimStrings{tapuCfg.Audience},
				ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
				IssuedAt:  jwt.NewNumericDate(time.Now()),
			},
			TokenType: "access_token",
			ClientID:  "dev-client",
			Username:  "dev-user",
			Scope:     "openid profile",
		}, nil
	}

	return oidcClient.Verify(ctx, rawToken)
}

// --- OIDC client (shared github.com/timsgarage/tapu/sdk/go/oidc) ---

var oidcClient *oidc.Client

// sanitizeRedirect only allows same-site absolute paths (defaults to the
// latios admin UI).
func sanitizeRedirect(redirect string) string {
	if r := oidc.SanitizeRedirect(redirect); r != "/" {
		return r
	}
	if redirect == "" {
		return "/latios/"
	}
	return "/latios/"
}

func bearerOrCookieToken(r *http.Request) string {
	return oidc.TokenFromRequest(r, authCookieName)
}

// --- HTTP handlers (thin wrappers around the shared oidc client) ---

// requireOIDC guards the tapu auth endpoints in local mode, where no OIDC
// client exists: send browsers to the local login page instead of panicking.
func requireOIDC(w http.ResponseWriter, r *http.Request) bool {
	if oidcClient != nil {
		return true
	}
	http.Redirect(w, r, "/latios/login?redirect="+url.QueryEscape(r.URL.Query().Get("redirect")), http.StatusFound)
	return false
}

// GET /latios-api/auth/login
func TapuLoginHandler(w http.ResponseWriter, r *http.Request) {
	if requireOIDC(w, r) {
		oidcClient.LoginHandler(w, r)
	}
}

// GET /latios-api/auth/callback
func TapuCallbackHandler(w http.ResponseWriter, r *http.Request) {
	if requireOIDC(w, r) {
		oidcClient.CallbackHandler(w, r)
	}
}

// POST /latios-api/auth/logout
func TapuLogoutHandler(w http.ResponseWriter, r *http.Request) {
	if requireOIDC(w, r) {
		oidcClient.LogoutHandler(w, r)
	}
}

// GET /latios-api/auth/mode
func AuthModeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"mode": tapuCfg.Mode})
}

// TapuMeHandler returns the claims of the current access token.
// GET /latios-api/auth/me
func TapuMeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	claims, err := verifyTokenStd(r, bearerOrCookieToken(r))
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch c := claims.(type) {
	case *tapujwt.Claims:
		json.NewEncoder(w).Encode(map[string]any{
			"mode":      tapuCfg.Mode,
			"sub":       c.Subject,
			"username":  c.Username,
			"client_id": c.ClientID,
			"scope":     c.Scope,
			"issuer":    c.Issuer,
			"expiresAt": c.ExpiresAt,
		})
	default:
		lc := claims.(*legacyClaims)
		json.NewEncoder(w).Encode(map[string]any{
			"mode":      tapuCfg.Mode,
			"username":  lc.Username,
			"expiresAt": lc.ExpiresAt,
		})
	}
}
