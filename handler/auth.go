package handler

import (
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"

	"github.com/timsalokat/latios_proxy/db"
)

var authCookieName = "latios_auth"

// Simple check if route requires security
func routeRequiresAuth(host string) bool {
	route, err := db.GetRoute(host)
	if err != nil {
		return true
	}
	return route.EnforceAuth
}

// AuthMiddleware checks for a valid Tapu access token (HttpOnly cookie or
// Bearer header) and redirects browsers to the login page if missing.
func AuthMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {

		// Login flow endpoints, static assets and the healthcheck skip auth
		if strings.HasPrefix(r.URL.Path, "/latios/assets/") ||
			r.URL.Path == "/latios/login" ||
			strings.HasPrefix(r.URL.Path, "/latios-api/auth/") ||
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

		claims, err := verifyTapuToken(r.Context(), bearerOrCookieToken(r))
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

		log.Printf("[AUTH] Authenticated user %s, proceeding", claims.Subject)
		next.ServeHTTP(w, r)

	})
}
