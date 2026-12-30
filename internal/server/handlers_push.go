package server

import (
	"errors"
	"net/http"
	"net/url"
	"strings"

	"aptask/internal/protocol"
	"aptask/internal/server/store"
)

func (s *Server) handleGetVAPIDKey(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"public_key": s.push.PublicKey(),
		"enabled":    s.push.Enabled(),
	})
}

func (s *Server) handleListPushSubscriptions(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	records, err := s.store.ListPushSubscriptionsByUser(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list push subscriptions")
		return
	}
	subs := make([]protocol.PushSubscription, 0, len(records))
	for _, rec := range records {
		subs = append(subs, rec.Public())
	}
	writeJSON(w, http.StatusOK, map[string]any{"subscriptions": subs})
}

func (s *Server) handleUpsertPushSubscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256DH string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
		P256DH    string `json:"p256dh"`
		Auth      string `json:"auth"`
		UserAgent string `json:"user_agent"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	endpoint := strings.TrimSpace(req.Endpoint)
	p256dh := strings.TrimSpace(req.Keys.P256DH)
	if p256dh == "" {
		p256dh = strings.TrimSpace(req.P256DH)
	}
	auth := strings.TrimSpace(req.Keys.Auth)
	if auth == "" {
		auth = strings.TrimSpace(req.Auth)
	}
	if endpoint == "" || p256dh == "" || auth == "" {
		writeError(w, http.StatusBadRequest, "endpoint, keys.p256dh, and keys.auth are required")
		return
	}

	parsed, err := url.Parse(endpoint)
	if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" {
		writeError(w, http.StatusBadRequest, "invalid push subscription endpoint URL")
		return
	}

	userAgent := strings.TrimSpace(req.UserAgent)
	if userAgent == "" {
		userAgent = r.UserAgent()
	}

	user := currentUser(r)
	sub, err := s.store.UpsertPushSubscription(r.Context(), user.ID, endpoint, p256dh, auth, userAgent)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "user not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to save push subscription")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"subscription": sub})
}

func (s *Server) handleDeletePushSubscription(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Endpoint string `json:"endpoint"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	endpoint := strings.TrimSpace(req.Endpoint)
	if endpoint == "" {
		writeError(w, http.StatusBadRequest, "endpoint is required")
		return
	}

	user := currentUser(r)
	if err := s.store.DeletePushSubscription(r.Context(), user.ID, endpoint); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete push subscription")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleTestPush(w http.ResponseWriter, r *http.Request) {
	user := currentUser(r)
	report, err := s.push.SendTest(r.Context(), user.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, report)
}
