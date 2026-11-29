package handler

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/timsalokat/latios_proxy/db"
	"golang.org/x/crypto/bcrypt"
)

var authCookieName = "latios_auth"
var jwtKey = []byte(os.Getenv("LATIOS_SECRET_KEY"))

// legacyClaims are the claims of the local-mode HS256 session token.
type legacyClaims struct {
	Username string `json:"username"`
	jwt.RegisteredClaims
}

// Simple check if route requires security
func routeRequiresAuth(host string) bool {
	route, err := db.GetRoute(host)
	if err != nil {
		return true
	}
	return route.EnforceAuth
}

// verifyTokenStd validates the session token according to the active auth mode.
func verifyTokenStd(r *http.Request, rawToken string) (any, error) {
	switch tapuCfg.Mode {
	case AuthModeTapu, AuthModeDev:
		return verifyTapuToken(r.Context(), rawToken)
	default:
		return verifyLegacyToken(rawToken)
	}
}

// verifyLegacyToken validates a local-mode HS256 session token.
func verifyLegacyToken(rawToken string) (*legacyClaims, error) {
	if len(jwtKey) == 0 {
		return nil, fmt.Errorf("LATIOS_SECRET_KEY is not set")
	}
	claims := &legacyClaims{}
	token, err := jwt.ParseWithClaims(rawToken, claims, func(t *jwt.Token) (interface{}, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return jwtKey, nil
	})
	if err != nil || !token.Valid {
		return nil, fmt.Errorf("invalid token: %w", err)
	}
	return claims, nil
}

func validateCredentials(username, password string) bool {
	var user db.User
	if err := db.Client.Where("username = ?", username).First(&user).Error; err != nil {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)) == nil
}

func generateLegacyToken(username string) (string, error) {
	claims := &legacyClaims{
		Username: username,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(time.Now().Add(24 * time.Hour)),
		},
	}
	return jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(jwtKey)
}

// AuthMiddleware checks for a valid session token (HttpOnly cookie or Bearer
// header) using the active auth mode, and redirects browsers to the login
// page if missing.
func AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		// Login flow endpoints, static assets and the healthcheck skip auth
		if strings.HasPrefix(r.URL.Path, "/latios/assets/") ||
			r.URL.Path == "/latios/login" ||
			strings.HasPrefix(r.URL.Path, "/latios-api/auth/") ||
			r.URL.Path == "/latios-api/login" ||
			r.URL.Path == "/latios-api/health" {
			next.ServeHTTP(w, r)
			return
		}

		log.Printf("[AUTH] Checking authentication for host: %s path: %s", r.Host, r.URL.Path)

		if !strings.HasPrefix(r.URL.Path, "/latios") && !routeRequiresAuth(r.Host) {
			log.Printf("[AUTH] Route does not require auth, proceeding")
			next.ServeHTTP(w, r)
			return
		}

		claims, err := verifyTokenStd(r, bearerOrCookieToken(r))
		if err != nil {
			log.Printf("[AUTH] Token verification failed: %v", err)
			if r.Method == http.MethodGet && !strings.HasPrefix(r.URL.Path, "/latios-api/") {
				loginURL := fmt.Sprintf("/latios/login?redirect=%s", url.QueryEscape(r.URL.String()))
				http.Redirect(w, r, loginURL, http.StatusFound)
			} else {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			}
			return
		}

		log.Printf("[AUTH] Authenticated (%s mode), proceeding", tapuCfg.Mode)
		_ = claims
		next.ServeHTTP(w, r)

	})
}

// LoginRequest is the body of the local-mode login endpoint.
type LoginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Redirect string `json:"redirect"`
}

// LoginHandler handles local-mode username/password login.
// POST /latios-api/login — in tapu mode it redirects to the OIDC flow instead.
func LoginHandler(w http.ResponseWriter, r *http.Request) {
	if tapuCfg.Mode == AuthModeTapu {
		http.Redirect(w, r, "/latios-api/auth/login?redirect="+url.QueryEscape(sanitizeRedirect(r.URL.Query().Get("redirect"))), http.StatusFound)
		return
	}

	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	var req LoginRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "Bad request", http.StatusBadRequest)
		return
	}

	if !validateCredentials(req.Username, req.Password) {
		log.Printf("[AUTH] Invalid credentials for user: %s", req.Username)
		http.Error(w, "Invalid credentials", http.StatusUnauthorized)
		return
	}

	token, err := generateLegacyToken(req.Username)
	if err != nil {
		http.Error(w, "Internal error", http.StatusInternalServerError)
		return
	}

	redirect := sanitizeRedirect(req.Redirect)
	http.SetCookie(w, &http.Cookie{
		Name:     authCookieName,
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   r.TLS != nil,
		Expires:  time.Now().Add(24 * time.Hour),
		SameSite: http.SameSiteLaxMode,
	})

	log.Printf("[AUTH] User %s logged in successfully, redirecting to %s", req.Username, redirect)
	http.Redirect(w, r, redirect, http.StatusFound)
}
