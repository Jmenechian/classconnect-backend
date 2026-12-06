package internal

import (
	"context"
	"crypto/subtle"
	"errors"
	"log"
	"net/http"
	"strings"

	"github.com/gorilla/mux"
)

type callerKey struct{}

// tokenFromRequest reads the Firebase ID token from the "Token" header (what
// the mobile app and ms-courses already send) or from "Authorization: Bearer".
func tokenFromRequest(r *http.Request) string {
	if token := r.Header.Get("Token"); token != "" {
		return token
	}
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return strings.TrimPrefix(auth, "Bearer ")
	}
	return ""
}

// callerFrom returns the authenticated user stored by requireAuth.
func callerFrom(ctx context.Context) (User, bool) {
	u, ok := ctx.Value(callerKey{}).(User)
	return u, ok
}

func (a *App) unauthorized(w http.ResponseWriter) {
	a.clientError(w, http.StatusUnauthorized, "No autorizado. Token inválido", "Missing or invalid auth token.")
}

func (a *App) forbidden(w http.ResponseWriter) {
	a.clientError(w, http.StatusForbidden, "Prohibido", "You are not allowed to perform this action.")
}

// requireAuth rejects requests without a valid token for a registered user
// and stores that user in the request context.
func (a *App) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		caller, err := a.Repository.Authenticate(tokenFromRequest(r))
		if err != nil {
			if !errors.Is(err, ErrUnauthorized) {
				log.Println("Auth error:", err)
				a.internalServerError(w)
				return
			}
			a.unauthorized(w)
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
	}
}

// requireSelfOrAdmin lets a user act on their own {id} only. Admins can act on anyone.
func (a *App) requireSelfOrAdmin(next http.HandlerFunc) http.HandlerFunc {
	return a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		caller, _ := callerFrom(r.Context())
		if !caller.IsAdmin && caller.Id != mux.Vars(r)["id"] {
			a.forbidden(w)
			return
		}
		next(w, r)
	})
}

// requireAdminOrService accepts an admin's token, or the shared service key
// (X-Service-Key, set with SERVICE_API_KEY) for calls from other services.
func (a *App) requireAdminOrService(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if key := r.Header.Get("X-Service-Key"); key != "" && a.ServiceKey != "" &&
			subtle.ConstantTimeCompare([]byte(key), []byte(a.ServiceKey)) == 1 {
			next(w, r)
			return
		}
		a.requireAuth(func(w http.ResponseWriter, r *http.Request) {
			if caller, _ := callerFrom(r.Context()); !caller.IsAdmin {
				a.forbidden(w)
				return
			}
			next(w, r)
		})(w, r)
	}
}
