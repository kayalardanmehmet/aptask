package server

import (
	"net/http"
	"strings"

	"aptask/internal/protocol"
)

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) {
	settings, err := s.store.GetWorkspaceSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace settings")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": settings,
		"defaults": protocol.DefaultWorkspaceSettings(),
	})
}

func (s *Server) handleUpdateSettings(w http.ResponseWriter, r *http.Request) {
	var req struct {
		DefaultModelTier *protocol.ModelTier                          `json:"default_model_tier"`
		RunnerTiers      map[protocol.RunnerType]protocol.RunnerTierMap `json:"runner_tiers"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	current, err := s.store.GetWorkspaceSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace settings")
		return
	}

	next := current
	if req.DefaultModelTier != nil {
		tier := protocol.ModelTier(strings.ToLower(strings.TrimSpace(string(*req.DefaultModelTier))))
		if !tier.IsConcrete() {
			writeError(w, http.StatusBadRequest, "default_model_tier must be 'fast', 'balanced', or 'deep'")
			return
		}
		next.DefaultModelTier = tier
	}

	if req.RunnerTiers != nil {
		merged := make(map[protocol.RunnerType]protocol.RunnerTierMap, len(current.RunnerTiers))
		for rt, m := range current.RunnerTiers {
			merged[rt] = m
		}
		for rt, m := range req.RunnerTiers {
			if !rt.IsValid() {
				writeError(w, http.StatusBadRequest, "runner_tiers keys must be 'agy' or 'claude'")
				return
			}
			for _, spec := range []protocol.TierModelSpec{m.Fast, m.Balanced, m.Deep} {
				if !protocol.IsValidEffort(spec.Effort) {
					writeError(w, http.StatusBadRequest, "effort must be one of '', 'none', 'low', 'medium', 'high', 'xhigh', 'max'")
					return
				}
			}
			merged[rt] = m
		}
		next.RunnerTiers = merged
	}

	saved, err := s.store.SaveWorkspaceSettings(r.Context(), next)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	s.hub.BroadcastClients(protocol.EventSettingsUpdated, protocol.SettingsUpdatedPayload{
		Settings: saved,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": saved,
		"defaults": protocol.DefaultWorkspaceSettings(),
	})
}
