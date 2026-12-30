package worktree

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

const defaultGitHubAPIBase = "https://api.github.com"

// PROptions configures GitHub PR creation or reuse after pushing a task branch.
type PROptions struct {
	WorktreePath  string
	RemoteURL     string
	BaseBranch    string
	HeadBranch    string
	Title         string
	Body          string
	ExistingPRURL string
	GHBinary      string
	GitHubToken   string
	GitHubAPIBase string
	HTTPClient    *http.Client
	LogFn         func(stream, line string)
}

// ParseGitHubRepo extracts owner and repo from HTTPS or SSH GitHub remote URLs.
func ParseGitHubRepo(remoteURL string) (owner, repo string, ok bool) {
	raw := strings.TrimSpace(remoteURL)
	if raw == "" {
		return "", "", false
	}

	var pathPart string
	switch {
	case strings.HasPrefix(raw, "git@github.com:"):
		pathPart = strings.TrimPrefix(raw, "git@github.com:")
	case strings.HasPrefix(raw, "ssh://git@github.com/"):
		pathPart = strings.TrimPrefix(raw, "ssh://git@github.com/")
	case strings.HasPrefix(raw, "https://github.com/"), strings.HasPrefix(raw, "http://github.com/"):
		u, err := url.Parse(raw)
		if err != nil || !strings.EqualFold(u.Host, "github.com") {
			return "", "", false
		}
		pathPart = strings.TrimPrefix(u.Path, "/")
	default:
		// Handle https://user@github.com/owner/repo.git
		if u, err := url.Parse(raw); err == nil && strings.EqualFold(u.Host, "github.com") {
			pathPart = strings.TrimPrefix(u.Path, "/")
		} else {
			return "", "", false
		}
	}

	pathPart = strings.TrimSuffix(strings.Trim(pathPart, "/"), ".git")
	parts := strings.Split(pathPart, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// EnsureGitHubPR ensures a GitHub PR exists for HeadBranch -> BaseBranch using a 3-tier strategy:
//  1. Existing PR URL reuse (if already a /pull/ URL)
//  2. `gh` CLI (`gh pr view` / `gh pr create`)
//  3. GitHub REST API (`GITHUB_TOKEN` / `GH_TOKEN`)
//  4. GitHub Compare URL fallback so reviewers always get a direct one-click link.
func EnsureGitHubPR(ctx context.Context, opts PROptions) (prURL string, method string, err error) {
	if existing := strings.TrimSpace(opts.ExistingPRURL); existing != "" && strings.Contains(existing, "/pull/") {
		logLine(opts.LogFn, "system", fmt.Sprintf("Updated existing GitHub PR: %s", existing))
		return existing, "existing", nil
	}

	owner, repo, isGitHub := ParseGitHubRepo(opts.RemoteURL)
	if !isGitHub {
		return "", "", nil
	}

	// Tier 1: Try `gh` CLI if available.
	ghBin := strings.TrimSpace(opts.GHBinary)
	if ghBin == "" {
		ghBin = "gh"
	}
	if ghPath, lookErr := exec.LookPath(ghBin); lookErr == nil {
		if existingURL, ok := ghViewPR(ctx, ghPath, opts.WorktreePath, opts.HeadBranch); ok {
			logLine(opts.LogFn, "system", fmt.Sprintf("Found existing GitHub PR via gh CLI: %s", existingURL))
			return existingURL, "gh-existing", nil
		}
		createdURL, ghErr := ghCreatePR(ctx, ghPath, opts)
		if ghErr == nil && createdURL != "" {
			logLine(opts.LogFn, "system", fmt.Sprintf("Created GitHub PR via gh CLI: %s", createdURL))
			return createdURL, "gh", nil
		}
		if ghErr != nil {
			logLine(opts.LogFn, "system", fmt.Sprintf("gh pr create unavailable (%v); trying GitHub API / compare fallback", ghErr))
		}
	}

	// Tier 2: GitHub REST API if token is configured.
	token := strings.TrimSpace(opts.GitHubToken)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if token != "" {
		apiURL, apiMethod, apiErr := ensureGitHubPRViaAPI(ctx, owner, repo, token, opts)
		if apiErr == nil && apiURL != "" {
			logLine(opts.LogFn, "system", fmt.Sprintf("GitHub PR ready via REST API (%s): %s", apiMethod, apiURL))
			return apiURL, apiMethod, nil
		}
		if apiErr != nil {
			logLine(opts.LogFn, "system", fmt.Sprintf("GitHub REST API PR creation failed (%v); falling back to compare URL", apiErr))
		}
	}

	// Tier 3: Direct GitHub compare URL fallback.
	compareURL := BuildGitHubCompareURL(owner, repo, opts.BaseBranch, opts.HeadBranch)
	logLine(opts.LogFn, "system", fmt.Sprintf("gh CLI / GITHUB_TOKEN not configured; generated GitHub compare link: %s", compareURL))
	return compareURL, "compare-url", nil
}

func BuildGitHubCompareURL(owner, repo, baseBranch, headBranch string) string {
	return fmt.Sprintf("https://github.com/%s/%s/compare/%s...%s?expand=1",
		url.PathEscape(owner),
		url.PathEscape(repo),
		escapeGitRefPath(baseBranch),
		escapeGitRefPath(headBranch),
	)
}

func escapeGitRefPath(ref string) string {
	parts := strings.Split(strings.TrimSpace(ref), "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

var httpURLRe = regexp.MustCompile(`https?://\S+`)

func ghViewPR(ctx context.Context, ghPath, dir, headBranch string) (string, bool) {
	cmd := exec.CommandContext(ctx, ghPath, "pr", "view", headBranch, "--json", "url")
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	var payload struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(out, &payload); err == nil && strings.TrimSpace(payload.URL) != "" {
		return strings.TrimSpace(payload.URL), true
	}
	return "", false
}

func ghCreatePR(ctx context.Context, ghPath string, opts PROptions) (string, error) {
	cmd := exec.CommandContext(ctx, ghPath,
		"pr", "create",
		"--base", opts.BaseBranch,
		"--head", opts.HeadBranch,
		"--title", opts.Title,
		"--body", opts.Body,
	)
	cmd.Dir = opts.WorktreePath
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(buf.String()))
	}
	if m := httpURLRe.FindString(buf.String()); m != "" {
		return strings.TrimSpace(m), nil
	}
	return strings.TrimSpace(buf.String()), nil
}

func ensureGitHubPRViaAPI(ctx context.Context, owner, repo, token string, opts PROptions) (string, string, error) {
	apiBase := strings.TrimRight(strings.TrimSpace(opts.GitHubAPIBase), "/")
	if apiBase == "" {
		apiBase = defaultGitHubAPIBase
	}
	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 20 * time.Second}
	}

	// Check for an existing open PR for this head branch first.
	listURL := fmt.Sprintf("%s/repos/%s/%s/pulls?head=%s:%s&state=open",
		apiBase, url.PathEscape(owner), url.PathEscape(repo),
		url.QueryEscape(owner), url.QueryEscape(opts.HeadBranch),
	)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, listURL, nil)
	if err != nil {
		return "", "", err
	}
	setGitHubHeaders(req, token)

	if resp, err := httpClient.Do(req); err == nil {
		defer resp.Body.Close()
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			var existing []struct {
				HTMLURL string `json:"html_url"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&existing); err == nil && len(existing) > 0 && existing[0].HTMLURL != "" {
				return existing[0].HTMLURL, "github-api-existing", nil
			}
		}
	}

	// Create a new PR.
	createPayload, err := json.Marshal(map[string]string{
		"title": opts.Title,
		"head":  opts.HeadBranch,
		"base":  opts.BaseBranch,
		"body":  opts.Body,
	})
	if err != nil {
		return "", "", err
	}

	createURL := fmt.Sprintf("%s/repos/%s/%s/pulls", apiBase, url.PathEscape(owner), url.PathEscape(repo))
	createReq, err := http.NewRequestWithContext(ctx, http.MethodPost, createURL, bytes.NewReader(createPayload))
	if err != nil {
		return "", "", err
	}
	setGitHubHeaders(createReq, token)
	createReq.Header.Set("Content-Type", "application/json")

	res, err := httpClient.Do(createReq)
	if err != nil {
		return "", "", err
	}
	defer res.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return "", "", err
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return "", "", fmt.Errorf("github api HTTP %d: %s", res.StatusCode, strings.TrimSpace(string(raw)))
	}

	var created struct {
		HTMLURL string `json:"html_url"`
	}
	if err := json.Unmarshal(raw, &created); err != nil {
		return "", "", err
	}
	if created.HTMLURL == "" {
		return "", "", fmt.Errorf("github api response missing html_url")
	}
	return created.HTMLURL, "github-api", nil
}

func setGitHubHeaders(req *http.Request, token string) {
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "aptask-cli")
}
