package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"aptask/internal/protocol"
)

const (
	RepoConfigFileName     = ".aptask.json"
	DefaultTimeoutMinutes  = 30
	DefaultBaseBranch      = "main"
	EnvConfigPathOverride  = "APTASK_CONFIG_PATH"
)

var ErrNotLoggedIn = errors.New("not logged in — run 'aptask login' first")

// LocalRepoBinding maps a server component to a local git checkout on this workstation.
type LocalRepoBinding struct {
	ComponentID   string `json:"component_id"`
	ProjectID     string `json:"project_id,omitempty"`
	ProjectName   string `json:"project_name,omitempty"`
	ComponentName string `json:"component_name,omitempty"`
	ComponentSlug string `json:"component_slug"`
	LocalPath     string `json:"local_path"`
}

// GlobalConfig is persisted at ~/.config/aptask/config.json (mode 0600).
type GlobalConfig struct {
	ServerURL    string             `json:"server_url"`
	WorkerToken  string             `json:"worker_token"`
	WorkerID     string             `json:"worker_id"`
	WorkerName   string             `json:"worker_name"`
	WorktreesDir string             `json:"worktrees_dir,omitempty"`
	Repos        []LocalRepoBinding `json:"repos,omitempty"`
}

func GlobalConfigPath() (string, error) {
	if override := strings.TrimSpace(os.Getenv(EnvConfigPathOverride)); override != "" {
		return ExpandHome(override)
	}
	if xdg := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME")); xdg != "" {
		return filepath.Join(xdg, "aptask", "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".config", "aptask", "config.json"), nil
}

func DefaultWorktreesDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".aptask", "worktrees"), nil
}

func ExpandHome(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", nil
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

func LoadGlobal() (GlobalConfig, error) {
	path, err := GlobalConfigPath()
	if err != nil {
		return GlobalConfig{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return GlobalConfig{}, ErrNotLoggedIn
		}
		return GlobalConfig{}, fmt.Errorf("read config %s: %w", path, err)
	}

	var cfg GlobalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return GlobalConfig{}, fmt.Errorf("parse config %s: %w", path, err)
	}
	if cfg.WorktreesDir == "" {
		if wt, err := DefaultWorktreesDir(); err == nil {
			cfg.WorktreesDir = wt
		}
	} else if expanded, err := ExpandHome(cfg.WorktreesDir); err == nil {
		cfg.WorktreesDir = expanded
	}
	return cfg, nil
}

func SaveGlobal(cfg GlobalConfig) error {
	path, err := GlobalConfigPath()
	if err != nil {
		return err
	}
	if cfg.WorktreesDir == "" {
		if wt, err := DefaultWorktreesDir(); err == nil {
			cfg.WorktreesDir = wt
		}
	}
	cfg.ServerURL = strings.TrimRight(strings.TrimSpace(cfg.ServerURL), "/")

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}

	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')

	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o600); err != nil {
		return fmt.Errorf("write temp config: %w", err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("replace config: %w", err)
	}
	return nil
}

func (c *GlobalConfig) UpsertRepoBinding(b LocalRepoBinding) {
	b.LocalPath = filepath.Clean(b.LocalPath)
	for i := range c.Repos {
		if c.Repos[i].ComponentID == b.ComponentID || filepath.Clean(c.Repos[i].LocalPath) == b.LocalPath {
			c.Repos[i] = b
			return
		}
	}
	c.Repos = append(c.Repos, b)
}

func (c GlobalConfig) FindRepoByComponentID(componentID string) (LocalRepoBinding, bool) {
	for _, r := range c.Repos {
		if r.ComponentID == componentID {
			return r, true
		}
	}
	return LocalRepoBinding{}, false
}

func (c GlobalConfig) ComponentIDs() []string {
	ids := make([]string, 0, len(c.Repos))
	for _, r := range c.Repos {
		if r.ComponentID != "" {
			ids = append(ids, r.ComponentID)
		}
	}
	return ids
}

func LoadRepoConfig(repoPath string) (protocol.RepoBindingConfig, error) {
	path := filepath.Join(repoPath, RepoConfigFileName)
	data, err := os.ReadFile(path)
	if err != nil {
		return protocol.RepoBindingConfig{}, err
	}
	var cfg protocol.RepoBindingConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return protocol.RepoBindingConfig{}, fmt.Errorf("parse %s: %w", path, err)
	}
	if cfg.TimeoutMinutes <= 0 {
		cfg.TimeoutMinutes = DefaultTimeoutMinutes
	}
	return cfg, nil
}

func SaveRepoConfig(repoPath string, cfg protocol.RepoBindingConfig) error {
	if cfg.TimeoutMinutes <= 0 {
		cfg.TimeoutMinutes = DefaultTimeoutMinutes
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	path := filepath.Join(repoPath, RepoConfigFileName)
	return os.WriteFile(path, data, 0o644)
}

// MacOSTCCProtectedFolder returns the macOS TCC-protected folder name ("Desktop", "Documents",
// or "Downloads") if path resides inside one of them on darwin, or "" otherwise.
// Background launchd daemons accessing these folders trigger macOS Privacy & Security prompts
// that can block open() indefinitely when running headless.
func MacOSTCCProtectedFolder(path string) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return ""
	}
	return DetectMacOSTCCFolder(path, home)
}

// DetectMacOSTCCFolder checks whether path is inside Desktop, Documents, or Downloads under homeDir.
func DetectMacOSTCCFolder(path, homeDir string) string {
	path = strings.TrimSpace(path)
	homeDir = strings.TrimSpace(homeDir)
	if path == "" || homeDir == "" {
		return ""
	}
	cleanPath := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleanPath); err == nil {
		cleanPath = resolved
	}
	cleanHome := filepath.Clean(homeDir)
	if resolved, err := filepath.EvalSymlinks(cleanHome); err == nil {
		cleanHome = resolved
	}
	for _, folder := range []string{"Desktop", "Documents", "Downloads"} {
		protected := filepath.Join(cleanHome, folder)
		rel, err := filepath.Rel(protected, cleanPath)
		if err != nil {
			continue
		}
		if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
			return folder
		}
	}
	return ""
}
