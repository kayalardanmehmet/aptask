package server

import (
	"errors"
	"net/http"
	"strings"

	"aptask/internal/server/store"
)

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	projects, err := s.store.ListProjects(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list projects")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name                   string `json:"name"`
		Slug                   string `json:"slug"`
		Description            string `json:"description"`
		CreateDefaultComponent *bool  `json:"create_default_component"`
		Components             []struct {
			Name          string `json:"name"`
			Slug          string `json:"slug"`
			RepoURL       string `json:"repo_url"`
			DefaultBranch string `json:"default_branch"`
		} `json:"components"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "project name is required")
		return
	}

	createDefault := len(req.Components) == 0
	if req.CreateDefaultComponent != nil {
		createDefault = *req.CreateDefaultComponent
	}

	project, err := s.store.CreateProject(r.Context(), req.Name, req.Slug, req.Description, createDefault)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "a project with this slug already exists")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create project")
		return
	}

	for _, c := range req.Components {
		if strings.TrimSpace(c.Name) == "" {
			continue
		}
		comp, err := s.store.CreateComponent(r.Context(), project.ID, c.Name, c.Slug, c.RepoURL, c.DefaultBranch)
		if err != nil {
			continue
		}
		project.Components = append(project.Components, comp)
	}

	writeJSON(w, http.StatusCreated, map[string]any{"project": project})
}

func (s *Server) handleGetProject(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.Context(), r.PathValue("id"))
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": project})
}

func (s *Server) handleUpdateProject(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeError(w, http.StatusBadRequest, "project name cannot be empty")
		return
	}

	project, err := s.store.UpdateProject(r.Context(), r.PathValue("id"), req.Name, req.Description)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update project")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"project": project})
}

func (s *Server) handleDeleteProject(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("id")
	keys, _ := s.store.ListAttachmentKeysByProject(r.Context(), projectID)
	if err := s.store.DeleteProject(r.Context(), projectID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete project")
		return
	}
	s.deleteStorageKeysAsync(keys)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// Components

func (s *Server) handleListComponents(w http.ResponseWriter, r *http.Request) {
	projectID := r.PathValue("projectId")
	if _, err := s.store.GetProject(r.Context(), projectID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load project")
		return
	}

	components, err := s.store.ListComponentsByProject(r.Context(), projectID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list components")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"components": components})
}

func (s *Server) handleCreateComponent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          string `json:"name"`
		Slug          string `json:"slug"`
		RepoURL       string `json:"repo_url"`
		DefaultBranch string `json:"default_branch"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if strings.TrimSpace(req.Name) == "" {
		writeError(w, http.StatusBadRequest, "component name is required")
		return
	}

	comp, err := s.store.CreateComponent(r.Context(), r.PathValue("projectId"), req.Name, req.Slug, req.RepoURL, req.DefaultBranch)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		if errors.Is(err, store.ErrConflict) {
			writeError(w, http.StatusConflict, "a component with this slug already exists in the project")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create component")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"component": comp})
}

func (s *Server) handleUpdateComponent(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name          *string `json:"name"`
		RepoURL       *string `json:"repo_url"`
		DefaultBranch *string `json:"default_branch"`
	}
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		writeError(w, http.StatusBadRequest, "component name cannot be empty")
		return
	}

	comp, err := s.store.UpdateComponent(r.Context(), r.PathValue("id"), req.Name, req.RepoURL, req.DefaultBranch)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "component not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to update component")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"component": comp})
}

func (s *Server) handleDeleteComponent(w http.ResponseWriter, r *http.Request) {
	compID := r.PathValue("id")
	keys, _ := s.store.ListAttachmentKeysByComponent(r.Context(), compID)
	if err := s.store.DeleteComponent(r.Context(), compID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, http.StatusNotFound, "component not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to delete component")
		return
	}
	s.deleteStorageKeysAsync(keys)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
