package handler

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/timsalokat/latios_proxy/config"
)

// Tapu OIDC integration for Latios.
//
// Login uses the OAuth 2.0 Authorization Code flow with PKCE (S256)
// against a Tapu IAM server. After a successful login the Tapu access
// token is stored in an HttpOnly cookie and every request is verified
// against the Tapu JWKS (Ed25519). No local passwords are used anymore.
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

type tapuConfig struct {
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
	tapuKeys.jwksURL = tapuCfg.IssuerURL + "/.well-known/jwks.json"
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
		log.Println("[TAPU] DEV MODE enabled — any token is accepted. Local development only!")
		return
	}

	if tapuCfg.IssuerURL == "" || tapuCfg.ClientID == "" || tapuCfg.Audience == "" {
		log.Fatal("[TAPU] TAPU_ISSUER_URL, TAPU_CLIENT_ID and TAPU_AUDIENCE must be set (or use TAPU_DEV_MODE=true locally)")
	}

	log.Printf("[TAPU] Configured issuer=%s client=%s audience=%s redirect=%s",
		tapuCfg.IssuerURL, tapuCfg.ClientID, tapuCfg.Audience, tapuCfg.RedirectURI)
}

// --- Claims ---

// tapuClaims mirrors the claims of a Tapu-issued access token.
type tapuClaims struct {
	jwt.RegisteredClaims
	TokenType string `json:"token_type"`
	ClientID  string `json:"client_id"`
	Username  string `json:"username,omitempty"`
	Scope     string `json:"scope"`
}

// --- JWKS key set (cached, Ed25519) ---

type tapuKeySet struct {
	jwksURL    string
	httpClient *http.Client

	mu         sync.RWMutex
	keys       map[string]ed25519.PublicKey
	fetchedAt  time.Time
	refreshTTL time.Duration
}

var tapuKeys = &tapuKeySet{
	httpClient: &http.Client{Timeout: 10 * time.Second},
	keys:       map[string]ed25519.PublicKey{},
	refreshTTL: 5 * time.Minute,
}

type jwksDocument struct {
	Keys []struct {
		KeyType string `json:"kty"`
		Curve   string `json:"crv"`
		KeyID   string `json:"kid"`
		X       string `json:"x"`
	} `json:"keys"`
}

func (ks *tapuKeySet) get(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	ks.mu.RLock()
	key, ok := ks.keys[kid]
	stale := time.Since(ks.fetchedAt) > ks.refreshTTL
	ks.mu.RUnlock()

	if ok && !stale {
		return key, nil
	}

	if err := ks.refresh(ctx); err != nil {
		ks.mu.RLock()
		key, ok = ks.keys[kid]
		ks.mu.RUnlock()
		if ok {
			return key, nil
		}
		return nil, fmt.Errorf("refresh JWKS: %w", err)
	}

	ks.mu.RLock()
	key, ok = ks.keys[kid]
	ks.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown key ID %q", kid)
	}
	return key, nil
}

func (ks *tapuKeySet) refresh(ctx context.Context) error {
	ks.mu.Lock()
	defer ks.mu.Unlock()

	if time.Since(ks.fetchedAt) <= ks.refreshTTL && len(ks.keys) > 0 {
		return nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ks.jwksURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := ks.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("JWKS endpoint returned status %d", resp.StatusCode)
	}

	var doc jwksDocument
	if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil {
		return err
	}

	keys := make(map[string]ed25519.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.KeyType != "OKP" || k.Curve != "Ed25519" {
			continue
		}
		raw, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(raw) != ed25519.PublicKeySize {
			continue
		}
		keys[k.KeyID] = ed25519.PublicKey(raw)
	}
	if len(keys) == 0 {
		return fmt.Errorf("JWKS contained no usable Ed25519 keys")
	}

	ks.keys = keys
	ks.fetchedAt = time.Now()
	return nil
}

// --- Token verification ---

// verifyTapuToken validates a raw Tapu access token against the JWKS and
// returns its claims. In dev mode any non-empty token is accepted.
func verifyTapuToken(ctx context.Context, rawToken string) (*tapuClaims, error) {
	if rawToken == "" {
		return nil, fmt.Errorf("missing token")
	}

	if tapuCfg.DevMode {
		return &tapuClaims{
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

	claims := &tapuClaims{}
	token, err := jwt.ParseWithClaims(rawToken, claims, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodEdDSA {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		kid, _ := t.Header["kid"].(string)
		return tapuKeys.get(ctx, kid)
	})
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("invalid token: %w", err)
	}

	if claims.Issuer != tapuCfg.IssuerURL {
		return nil, fmt.Errorf("invalid issuer %q", claims.Issuer)
	}
	if tapuCfg.Audience != "" && !slices.Contains(claims.Audience, tapuCfg.Audience) {
		return nil, fmt.Errorf("invalid audience %q", claims.Audience)
	}
	return claims, nil
}

// --- Helpers ---

func randomBase64URL(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func pkceChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// sanitizeRedirect only allows same-site absolute paths.
func sanitizeRedirect(redirect string) string {
	if redirect == "" {
		return "/latios/"
	}
	if !strings.HasPrefix(redirect, "/") || strings.HasPrefix(redirect, "//") {
		return "/latios/"
	}
	return redirect
}

func bearerOrCookieToken(r *http.Request) string {
	if cookie, err := r.Cookie(authCookieName); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	header := r.Header.Get("Authorization")
	if strings.HasPrefix(header, "Bearer ") {
		return strings.TrimPrefix(header, "Bearer ")
	}
	return ""
}

// --- HTTP handlers ---

const oauthStateCookie = "latios_oauth_state"

// TapuLoginHandler redirects the user to the Tapu authorize endpoint.
// GET /latios-api/auth/login?redirect=/latios/
func TapuLoginHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	state, err := randomBase64URL(24)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	verifier, err := randomBase64URL(48)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}

	redirect := sanitizeRedirect(r.URL.Query().Get("redirect"))

	// state cookie binds this browser to the flow (CSRF protection)
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookie,
		Value:    state + "|" + verifier + "|" + redirect,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		Expires:  time.Now().Add(10 * time.Minute),
		SameSite: http.SameSiteLaxMode,
	})

	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", tapuCfg.ClientID)
	q.Set("redirect_uri", tapuCfg.RedirectURI)
	q.Set("scope", "openid profile")
	q.Set("state", state)
	q.Set("audience", tapuCfg.Audience)
	q.Set("code_challenge", pkceChallenge(verifier))
	q.Set("code_challenge_method", "S256")

	authURL := tapuCfg.IssuerURL + "/oauth/authorize?" + q.Encode()
	log.Printf("[TAPU] Redirecting to authorize endpoint for redirect=%s", redirect)
	http.Redirect(w, r, authURL, http.StatusFound)
}

type tokenResponse struct {
	AccessToken string `json:"access_token"`
	TokenType   string `json:"token_type"`
	ExpiresIn   int64  `json:"expires_in"`
	IDToken     string `json:"id_token"`
	Scope       string `json:"scope"`
}

// TapuCallbackHandler handles the redirect back from Tapu, exchanges the
// code for tokens and sets the access token as HttpOnly cookie.
// GET /latios-api/auth/callback?code=...&state=...
func TapuCallbackHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	stateCookie, err := r.Cookie(oauthStateCookie)
	if err != nil {
		http.Error(w, "Missing OAuth state", http.StatusBadRequest)
		return
	}
	parts := strings.SplitN(stateCookie.Value, "|", 3)
	if len(parts) != 3 {
		http.Error(w, "Invalid OAuth state", http.StatusBadRequest)
		return
	}
	expectedState, verifier, redirect := parts[0], parts[1], parts[2]

	if r.URL.Query().Get("state") != expectedState {
		http.Error(w, "OAuth state mismatch", http.StatusBadRequest)
		return
	}

	if oauthErr := r.URL.Query().Get("error"); oauthErr != "" {
		log.Printf("[TAPU] Authorize returned error: %s (%s)", oauthErr, r.URL.Query().Get("error_description"))
		http.Error(w, "Authorization failed: "+oauthErr, http.StatusBadRequest)
		return
	}

	code := r.URL.Query().Get("code")
	if code == "" {
		http.Error(w, "Missing authorization code", http.StatusBadRequest)
		return
	}

	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", tapuCfg.RedirectURI)
	form.Set("code_verifier", verifier)
	if tapuCfg.ClientSecret == "" {
		// public client: identify via form field
		form.Set("client_id", tapuCfg.ClientID)
	}

	req, err := http.NewRequestWithContext(r.Context(), http.MethodPost,
		tapuCfg.IssuerURL+"/oauth/token", strings.NewReader(form.Encode()))
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if tapuCfg.ClientSecret != "" {
		// confidential client: HTTP Basic auth
		req.SetBasicAuth(tapuCfg.ClientID, tapuCfg.ClientSecret)
	}

	resp, err := tapuKeys.httpClient.Do(req)
	if err != nil {
		log.Printf("[TAPU] Token exchange failed: %v", err)
		http.Error(w, "Token exchange failed", http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Printf("[TAPU] Token endpoint returned status %d", resp.StatusCode)
		http.Error(w, "Token exchange rejected", http.StatusUnauthorized)
		return
	}

	var tokens tokenResponse
	if err := json.NewDecoder(resp.Body).Decode(&tokens); err != nil || tokens.AccessToken == "" {
		http.Error(w, "Invalid token response", http.StatusBadGateway)
		return
	}

	expires := time.Now().Add(24 * time.Hour)
	if tokens.ExpiresIn > 0 {
		expires = time.Now().Add(time.Duration(tokens.ExpiresIn) * time.Second)
	}

	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    tokens.AccessToken,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		Expires:  expires,
		SameSite: http.SameSiteLaxMode,
	})
	// clear the state cookie
	http.SetCookie(w, &http.Cookie{
		Name:     oauthStateCookie,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Expires:  time.Unix(0, 0),
		SameSite: http.SameSiteLaxMode,
	})

	log.Printf("[TAPU] Login successful, redirecting to %s", redirect)
	http.Redirect(w, r, sanitizeRedirect(redirect), http.StatusFound)
}

// TapuLogoutHandler clears the auth cookie.
// POST /latios-api/auth/logout
func TapuLogoutHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Expires:  time.Unix(0, 0),
		SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

// TapuMeHandler returns the claims of the current access token.
// GET /latios-api/auth/me
func TapuMeHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	claims, err := verifyTapuToken(r.Context(), bearerOrCookieToken(r))
	if err != nil {
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]any{
		"sub":       claims.Subject,
		"username":  claims.Username,
		"client_id": claims.ClientID,
		"scope":     claims.Scope,
		"issuer":    claims.Issuer,
		"expiresAt": claims.ExpiresAt,
	})
}
