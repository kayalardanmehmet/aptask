package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"aptask/internal/protocol"
)

func (s *Store) CreateProject(ctx context.Context, name, slug, description string, createDefaultComponent bool) (protocol.Project, error) {
	name = strings.TrimSpace(name)
	if slug == "" {
		slug = Slugify(name)
	} else {
		slug = Slugify(slug)
	}

	p := protocol.Project{
		ID:          NewID("prj"),
		Name:        name,
		Slug:        slug,
		Description: strings.TrimSpace(description),
		CreatedAt:   time.Now().UTC(),
		Components:  []protocol.Component{},
	}

	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return protocol.Project{}, err
	}
	defer func() { _ = tx.Rollback() }()

	_, err = tx.ExecContext(ctx,
		`INSERT INTO projects (id, name, slug, description, created_at) VALUES (?, ?, ?, ?, ?)`,
		p.ID, p.Name, p.Slug, p.Description, p.CreatedAt,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return protocol.Project{}, ErrConflict
		}
		return protocol.Project{}, err
	}

	if createDefaultComponent {
		comp := protocol.Component{
			ID:            NewID("cmp"),
			ProjectID:     p.ID,
			Name:          "Default",
			Slug:          "default",
			RepoURL:       "",
			DefaultBranch: "main",
			CreatedAt:     p.CreatedAt,
		}
		_, err = tx.ExecContext(ctx,
			`INSERT INTO components (id, project_id, name, slug, repo_url, default_branch, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			comp.ID, comp.ProjectID, comp.Name, comp.Slug, comp.RepoURL, comp.DefaultBranch, comp.CreatedAt,
		)
		if err != nil {
			return protocol.Project{}, err
		}
		p.Components = append(p.Components, comp)
	}

	if err := tx.Commit(); err != nil {
		return protocol.Project{}, err
	}
	return p, nil
}

func (s *Store) ListProjects(ctx context.Context) ([]protocol.Project, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, slug, description, created_at FROM projects ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	projects := make([]protocol.Project, 0)
	for rows.Next() {
		var p protocol.Project
		if err := rows.Scan(&p.ID, &p.Name, &p.Slug, &p.Description, &p.CreatedAt); err != nil {
			return nil, err
		}
		p.CreatedAt = p.CreatedAt.UTC()
		p.Components = []protocol.Component{}
		projects = append(projects, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	for i := range projects {
		comps, err := s.ListComponentsByProject(ctx, projects[i].ID)
		if err != nil {
			return nil, err
		}
		projects[i].Components = comps
	}
	return projects, nil
}

func (s *Store) GetProject(ctx context.Context, id string) (protocol.Project, error) {
	var p protocol.Project
	err := s.db.QueryRowContext(ctx, `SELECT id, name, slug, description, created_at FROM projects WHERE id = ?`, id).
		Scan(&p.ID, &p.Name, &p.Slug, &p.Description, &p.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Project{}, ErrNotFound
	}
	if err != nil {
		return protocol.Project{}, err
	}
	p.CreatedAt = p.CreatedAt.UTC()
	comps, err := s.ListComponentsByProject(ctx, p.ID)
	if err != nil {
		return protocol.Project{}, err
	}
	p.Components = comps
	return p, nil
}

func (s *Store) UpdateProject(ctx context.Context, id string, name, description *string) (protocol.Project, error) {
	p, err := s.GetProject(ctx, id)
	if err != nil {
		return protocol.Project{}, err
	}
	if name != nil {
		p.Name = strings.TrimSpace(*name)
	}
	if description != nil {
		p.Description = strings.TrimSpace(*description)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE projects SET name = ?, description = ? WHERE id = ?`, p.Name, p.Description, p.ID)
	if err != nil {
		return protocol.Project{}, err
	}
	return p, nil
}

func (s *Store) DeleteProject(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM projects WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// Components

func (s *Store) CreateComponent(ctx context.Context, projectID, name, slug, repoURL, defaultBranch string) (protocol.Component, error) {
	name = strings.TrimSpace(name)
	if slug == "" {
		slug = Slugify(name)
	} else {
		slug = Slugify(slug)
	}
	if strings.TrimSpace(defaultBranch) == "" {
		defaultBranch = "main"
	}

	c := protocol.Component{
		ID:            NewID("cmp"),
		ProjectID:     projectID,
		Name:          name,
		Slug:          slug,
		RepoURL:       strings.TrimSpace(repoURL),
		DefaultBranch: strings.TrimSpace(defaultBranch),
		CreatedAt:     time.Now().UTC(),
	}
	_, err := s.db.ExecContext(ctx,
		`INSERT INTO components (id, project_id, name, slug, repo_url, default_branch, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		c.ID, c.ProjectID, c.Name, c.Slug, c.RepoURL, c.DefaultBranch, c.CreatedAt,
	)
	if err != nil {
		if isUniqueConstraintErr(err) {
			return protocol.Component{}, ErrConflict
		}
		if isForeignKeyErr(err) {
			return protocol.Component{}, ErrNotFound
		}
		return protocol.Component{}, err
	}
	return c, nil
}

func (s *Store) ListComponentsByProject(ctx context.Context, projectID string) ([]protocol.Component, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, project_id, name, slug, repo_url, default_branch, created_at
		FROM components WHERE project_id = ? ORDER BY created_at ASC
	`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	comps := make([]protocol.Component, 0)
	for rows.Next() {
		var c protocol.Component
		if err := rows.Scan(&c.ID, &c.ProjectID, &c.Name, &c.Slug, &c.RepoURL, &c.DefaultBranch, &c.CreatedAt); err != nil {
			return nil, err
		}
		c.CreatedAt = c.CreatedAt.UTC()
		comps = append(comps, c)
	}
	return comps, rows.Err()
}

func (s *Store) GetComponent(ctx context.Context, id string) (protocol.Component, error) {
	var c protocol.Component
	err := s.db.QueryRowContext(ctx, `
		SELECT id, project_id, name, slug, repo_url, default_branch, created_at
		FROM components WHERE id = ?
	`, id).Scan(&c.ID, &c.ProjectID, &c.Name, &c.Slug, &c.RepoURL, &c.DefaultBranch, &c.CreatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.Component{}, ErrNotFound
	}
	if err != nil {
		return protocol.Component{}, err
	}
	c.CreatedAt = c.CreatedAt.UTC()
	return c, nil
}

func (s *Store) UpdateComponent(ctx context.Context, id string, name, repoURL, defaultBranch *string) (protocol.Component, error) {
	c, err := s.GetComponent(ctx, id)
	if err != nil {
		return protocol.Component{}, err
	}
	if name != nil {
		c.Name = strings.TrimSpace(*name)
	}
	if repoURL != nil {
		c.RepoURL = strings.TrimSpace(*repoURL)
	}
	if defaultBranch != nil && strings.TrimSpace(*defaultBranch) != "" {
		c.DefaultBranch = strings.TrimSpace(*defaultBranch)
	}
	_, err = s.db.ExecContext(ctx,
		`UPDATE components SET name = ?, repo_url = ?, default_branch = ? WHERE id = ?`,
		c.Name, c.RepoURL, c.DefaultBranch, c.ID,
	)
	if err != nil {
		return protocol.Component{}, err
	}
	return c, nil
}

func (s *Store) DeleteComponent(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM components WHERE id = ?`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}
