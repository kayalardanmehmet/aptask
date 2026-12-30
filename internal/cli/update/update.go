package update

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAPIBaseURL      = "https://api.github.com"
	defaultDownloadBaseURL = "https://github.com"
	maxArchiveBytes        = 128 << 20 // 128 MiB safety cap
	maxBinaryBytes         = 128 << 20
)

// Options configures a self-update check or installation for the aptask CLI binary.
type Options struct {
	CurrentVersion   string
	RequestedVersion string // Optional tag or semver (e.g. "v0.1.2" or "0.1.2"); empty = latest
	Repo             string // GitHub repository in "owner/name" format
	CheckOnly        bool
	Force            bool
	ExecPath         string // Optional override; defaults to resolved os.Executable()
	OS               string // Optional override; defaults to runtime.GOOS
	Arch             string // Optional override; defaults to runtime.GOARCH
	APIBaseURL       string // Optional override for tests
	DownloadBaseURL  string // Optional override for tests
	HTTPClient       *http.Client
	GitHubToken      string // Optional token (defaults to GITHUB_TOKEN env if set)
}

// Result describes the outcome of an update check or installation.
type Result struct {
	Repo            string
	CurrentVersion  string
	TargetVersion   string
	ExecPath        string
	UpdateAvailable bool
	Updated         bool
}

// ResolveRepo selects the release repository in priority order without hardcoding any personal URL:
//  1. explicit --repo flag
//  2. APTASK_RELEASE_REPO environment variable
//  3. build-time injected protocol.ReleaseRepo
func ResolveRepo(flagValue, envValue, buildDefault string) string {
	for _, candidate := range []string{flagValue, envValue, buildDefault} {
		normalized := NormalizeRepo(candidate)
		if normalized != "" {
			return normalized
		}
	}
	return ""
}

// NormalizeRepo normalizes "owner/repo" or a full GitHub URL into "owner/repo".
func NormalizeRepo(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(s, "https://github.com/")
	s = strings.TrimPrefix(s, "http://github.com/")
	s = strings.TrimPrefix(s, "git@github.com:")
	s = strings.TrimSuffix(s, ".git")
	s = strings.Trim(s, "/")
	parts := strings.Split(s, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return ""
	}
	return parts[0] + "/" + parts[1]
}

// Run checks for a release and, unless CheckOnly is set, atomically replaces the CLI binary.
func Run(ctx context.Context, opts Options) (Result, error) {
	repo := NormalizeRepo(opts.Repo)
	if repo == "" {
		return Result{}, errors.New("release repository not configured — pass --repo <owner/repo> or set APTASK_RELEASE_REPO")
	}

	goos := strings.TrimSpace(opts.OS)
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := strings.TrimSpace(opts.Arch)
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	if goos != "darwin" && goos != "linux" {
		return Result{}, fmt.Errorf("unsupported OS %q (supported: darwin, linux)", goos)
	}
	if goarch != "amd64" && goarch != "arm64" {
		return Result{}, fmt.Errorf("unsupported architecture %q (supported: amd64, arm64)", goarch)
	}

	apiBase := strings.TrimRight(strings.TrimSpace(opts.APIBaseURL), "/")
	if apiBase == "" {
		apiBase = defaultAPIBaseURL
	}
	dlBase := strings.TrimRight(strings.TrimSpace(opts.DownloadBaseURL), "/")
	if dlBase == "" {
		dlBase = defaultDownloadBaseURL
	}

	httpClient := opts.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 60 * time.Second}
	}
	token := strings.TrimSpace(opts.GitHubToken)
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	}

	execPath := strings.TrimSpace(opts.ExecPath)
	if execPath == "" {
		p, err := os.Executable()
		if err != nil {
			return Result{}, fmt.Errorf("locate current executable: %w", err)
		}
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			p = resolved
		}
		execPath = p
	}

	targetTag, err := resolveTargetTag(ctx, httpClient, apiBase, repo, opts.RequestedVersion, opts.CurrentVersion, token)
	if err != nil {
		return Result{}, err
	}

	currentClean := strings.TrimPrefix(strings.TrimSpace(opts.CurrentVersion), "v")
	targetClean := strings.TrimPrefix(strings.TrimSpace(targetTag), "v")

	res := Result{
		Repo:           repo,
		CurrentVersion: currentClean,
		TargetVersion:  targetClean,
		ExecPath:       execPath,
	}

	cmp, comparable := compareSemver(currentClean, targetClean)
	switch {
	case opts.RequestedVersion != "":
		res.UpdateAvailable = currentClean != targetClean
	case comparable:
		res.UpdateAvailable = cmp < 0
	default:
		// Non-semver dev build (e.g. git hash): treat any official release as an available update.
		res.UpdateAvailable = currentClean != targetClean
	}

	if opts.CheckOnly || (!res.UpdateAvailable && !opts.Force) {
		return res, nil
	}

	archiveName := fmt.Sprintf("aptask_%s_%s_%s.tar.gz", targetClean, goos, goarch)
	releaseBase := fmt.Sprintf("%s/%s/releases/download/%s", dlBase, repo, targetTag)

	checksumsBytes, err := httpGetBytes(ctx, httpClient, releaseBase+"/checksums.txt", opts.CurrentVersion, token, 1<<20)
	if err != nil {
		return res, fmt.Errorf("download checksums.txt for %s: %w", targetTag, err)
	}
	expectedSHA, ok := findChecksum(checksumsBytes, archiveName)
	if !ok {
		return res, fmt.Errorf("checksum entry not found for %s in %s/checksums.txt", archiveName, targetTag)
	}

	archiveBytes, err := httpGetBytes(ctx, httpClient, releaseBase+"/"+archiveName, opts.CurrentVersion, token, maxArchiveBytes)
	if err != nil {
		return res, fmt.Errorf("download %s: %w", archiveName, err)
	}

	sum := sha256.Sum256(archiveBytes)
	actualSHA := hex.EncodeToString(sum[:])
	if !strings.EqualFold(actualSHA, expectedSHA) {
		return res, fmt.Errorf("checksum mismatch for %s: expected %s, got %s", archiveName, expectedSHA, actualSHA)
	}

	binBytes, err := extractBinaryFromTarGz(archiveBytes, "aptask")
	if err != nil {
		return res, fmt.Errorf("extract aptask from %s: %w", archiveName, err)
	}

	if err := atomicReplaceExecutable(execPath, binBytes); err != nil {
		return res, err
	}

	res.Updated = true
	return res, nil
}

func resolveTargetTag(ctx context.Context, hc *http.Client, apiBase, repo, requested, currentVersion, token string) (string, error) {
	req := strings.TrimSpace(requested)
	if req != "" && !strings.EqualFold(req, "latest") {
		if !strings.HasPrefix(req, "v") {
			req = "v" + req
		}
		return req, nil
	}

	url := fmt.Sprintf("%s/repos/%s/releases/latest", apiBase, repo)
	body, err := httpGetBytes(ctx, hc, url, currentVersion, token, 2<<20)
	if err != nil {
		return "", fmt.Errorf("check latest release from %s: %w", repo, err)
	}
	var payload struct {
		TagName string `json:"tag_name"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return "", fmt.Errorf("parse latest release response: %w", err)
	}
	tag := strings.TrimSpace(payload.TagName)
	if tag == "" {
		return "", fmt.Errorf("no releases found for %s", repo)
	}
	return tag, nil
}

func httpGetBytes(ctx context.Context, hc *http.Client, url, currentVersion, token string, maxBytes int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "aptask/"+strings.TrimPrefix(strings.TrimSpace(currentVersion), "v"))
	req.Header.Set("Accept", "application/vnd.github+json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}

	resp, err := hc.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("HTTP %d from %s: %s", resp.StatusCode, url, strings.TrimSpace(string(snippet)))
	}

	limited := io.LimitReader(resp.Body, maxBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("response from %s exceeds maximum allowed size (%d bytes)", url, maxBytes)
	}
	return data, nil
}

func findChecksum(checksums []byte, filename string) (string, bool) {
	scanner := bufio.NewScanner(strings.NewReader(string(checksums)))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) >= 2 && strings.TrimPrefix(fields[1], "*") == filename {
			return strings.TrimSpace(fields[0]), true
		}
	}
	return "", false
}

func extractBinaryFromTarGz(archive []byte, binaryName string) ([]byte, error) {
	gz, err := gzip.NewReader(strings.NewReader(string(archive)))
	if err != nil {
		return nil, fmt.Errorf("open gzip stream: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read tar entry: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		if filepath.Base(hdr.Name) != binaryName {
			continue
		}
		data, err := io.ReadAll(io.LimitReader(tr, maxBinaryBytes+1))
		if err != nil {
			return nil, fmt.Errorf("read %s from archive: %w", binaryName, err)
		}
		if int64(len(data)) > maxBinaryBytes {
			return nil, fmt.Errorf("extracted %s exceeds size limit", binaryName)
		}
		if len(data) == 0 {
			return nil, fmt.Errorf("extracted %s binary is empty", binaryName)
		}
		return data, nil
	}
	return nil, fmt.Errorf("binary %q not found in release archive", binaryName)
}

func atomicReplaceExecutable(execPath string, newBinary []byte) error {
	dir := filepath.Dir(execPath)
	base := filepath.Base(execPath)

	mode := os.FileMode(0o755)
	if info, err := os.Stat(execPath); err == nil {
		mode = info.Mode().Perm() | 0o111
	}

	tmp, err := os.CreateTemp(dir, "."+base+".update-*")
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("permission denied writing to %s (try running with sudo or reinstalling to ~/.local/bin): %w", dir, err)
		}
		return fmt.Errorf("create temp file in %s: %w", dir, err)
	}
	tmpPath := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(newBinary); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write updated binary: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod updated binary: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close updated binary: %w", err)
	}

	if err := os.Rename(tmpPath, execPath); err != nil {
		if errors.Is(err, os.ErrPermission) {
			return fmt.Errorf("permission denied replacing %s (try running with sudo): %w", execPath, err)
		}
		return fmt.Errorf("replace %s: %w", execPath, err)
	}
	cleanup = false
	return nil
}

// compareSemver compares two v-stripped semver strings (major.minor.patch[-pre]).
// Returns (-1/0/+1, true) when both are valid semver, or (0, false) otherwise.
func compareSemver(a, b string) (int, bool) {
	pa, okA := parseSemver(a)
	pb, okB := parseSemver(b)
	if !okA || !okB {
		return 0, false
	}
	for i := 0; i < 3; i++ {
		if pa.nums[i] < pb.nums[i] {
			return -1, true
		}
		if pa.nums[i] > pb.nums[i] {
			return 1, true
		}
	}
	switch {
	case pa.pre == "" && pb.pre == "":
		return 0, true
	case pa.pre == "" && pb.pre != "":
		return 1, true
	case pa.pre != "" && pb.pre == "":
		return -1, true
	case pa.pre < pb.pre:
		return -1, true
	case pa.pre > pb.pre:
		return 1, true
	default:
		return 0, true
	}
}

type semver struct {
	nums [3]int
	pre  string
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "v")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	var pre string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	var nums [3]int
	for i := 0; i < 3; i++ {
		n, err := strconv.Atoi(parts[i])
		if err != nil || n < 0 {
			return semver{}, false
		}
		nums[i] = n
	}
	return semver{nums: nums, pre: pre}, true
}
