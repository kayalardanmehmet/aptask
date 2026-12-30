package server

import (
	"context"
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

const (
	sessionCookieName = "aptask_session"
	sessionTTL        = 90 * 24 * time.Hour // Long-lived PWA session (90 days)
)

type ctxKey string

const (
	ctxKeyUser   ctxKey = "auth_user"
	ctxKeyWorker ctxKey = "auth_worker"
)

// BootstrapAdmin creates the initial admin account on first boot if no users exist.
func (s *Server) BootstrapAdmin(ctx context.Context) error {
	count, err := s.store.CountUsers(ctx)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}

	password := strings.TrimSpace(s.cfg.AdminPassword)
	if password == "" {
		password = "changeme123"
		log.Printf("WARNING: APTASK_ADMIN_PASSWORD is not set; bootstrapped default dev password for %s — change immediately in production!", s.cfg.AdminEmail)
	}

	hash, err := HashPassword(password)
	if err != nil {
		return err
	}

	user, err := s.store.CreateUser(ctx, s.cfg.AdminEmail, s.cfg.AdminName, hash, protocol.RoleAdmin)
	if err != nil {
		return err
	}
	log.Printf("Bootstrapped initial admin user: %s (%s)", user.Email, user.ID)
	return nil
}

func HashPassword(password string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(b), err
}

func VerifyPassword(hash, password string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(password)) == nil
}

func extractSessionToken(r *http.Request) string {
	if auth := strings.TrimSpace(r.Header.Get("Authorization")); auth != "" {
		if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
			return strings.TrimSpace(auth[7:])
		}
	}
	if c, err := r.Cookie(sessionCookieName); err == nil && c.Value != "" {
		return c.Value
	}
	return ""
}

func extractBearerToken(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func (s *Server) requireUser(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractSessionToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		user, err := s.store.GetUserBySessionToken(r.Context(), token)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusUnauthorized, "invalid or expired session")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to verify session")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyUser, user)
		next(w, r.WithContext(ctx))
	}
}

func (s *Server) requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return s.requireUser(func(w http.ResponseWriter, r *http.Request) {
		user := currentUser(r)
		if user.Role != protocol.RoleAdmin {
			writeError(w, http.StatusForbidden, "admin access required")
			return
		}
		next(w, r)
	})
}

func (s *Server) requireWorker(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		token := extractBearerToken(r)
		if token == "" {
			writeError(w, http.StatusUnauthorized, "worker bearer token required")
			return
		}
		worker, err := s.store.GetWorkerByToken(r.Context(), token)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeError(w, http.StatusUnauthorized, "invalid worker token")
				return
			}
			writeError(w, http.StatusInternalServerError, "failed to verify worker token")
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyWorker, worker)
		next(w, r.WithContext(ctx))
	}
}

func currentUser(r *http.Request) protocol.User {
	u, _ := r.Context().Value(ctxKeyUser).(protocol.User)
	return u
}

func currentWorker(r *http.Request) protocol.Worker {
	w, _ := r.Context().Value(ctxKeyWorker).(protocol.Worker)
	return w
}

func (s *Server) setSessionCookie(w http.ResponseWriter, token string, expiresAt time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    token,
		Path:     "/",
		Expires:  expiresAt,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}
