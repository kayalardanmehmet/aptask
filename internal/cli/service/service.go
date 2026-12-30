package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"aptask/internal/cli/config"
)

const (
	LaunchdLabel      = "io.aptask.daemon"
	SystemdUnitName   = "aptask-daemon.service"
	DefaultLogLines   = 100
)

// Options holds the resolved paths and environment baked into the OS service manifest.
type Options struct {
	BinaryPath string
	ConfigPath string // optional override (APTASK_CONFIG_PATH)
	LogPath    string
	HomeDir    string
	EnvPATH    string
}

// StatusInfo reports the installation and runtime state of the background daemon service.
type StatusInfo struct {
	Platform    string
	Installed   bool
	Running     bool
	PID         int
	ServicePath string
	LogPath     string
	Detail      string
}

// Manager controls the OS background service lifecycle for `aptask daemon`.
type Manager interface {
	Install(ctx context.Context) error
	Uninstall(ctx context.Context) error
	Start(ctx context.Context) error
	Stop(ctx context.Context) error
	Restart(ctx context.Context) error
	Status(ctx context.Context) (StatusInfo, error)
	ServicePath() string
	LogPath() string
}

// ResolveDefaultOptions detects the current binary, home directory, log path, and enriched PATH.
func ResolveDefaultOptions() (Options, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Options{}, fmt.Errorf("resolve home dir: %w", err)
	}
	exe, err := os.Executable()
	if err != nil {
		return Options{}, fmt.Errorf("resolve aptask binary path: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}

	return Options{
		BinaryPath: exe,
		ConfigPath: strings.TrimSpace(os.Getenv(config.EnvConfigPathOverride)),
		LogPath:    DefaultLogPath(home),
		HomeDir:    home,
		EnvPATH:    BuildServicePATH(os.Getenv("PATH"), home),
	}, nil
}

// DefaultLogPath returns ~/.aptask/logs/daemon.log.
func DefaultLogPath(homeDir string) string {
	return filepath.Join(homeDir, ".aptask", "logs", "daemon.log")
}

// New returns the OS-specific service manager for macOS (launchd) or Linux (systemd).
func New(opts Options) (Manager, error) {
	switch runtime.GOOS {
	case "darwin":
		return NewLaunchdManager(opts), nil
	case "linux":
		return NewSystemdManager(opts), nil
	default:
		return nil, fmt.Errorf("background OS service management is supported on macOS (launchd) and Linux (systemd), not %s", runtime.GOOS)
	}
}

// BuildServicePATH preserves the installing shell's PATH and appends common user/Homebrew tool directories
// so background daemons can locate agy, claude, git, gh, node, go, etc.
func BuildServicePATH(currentPATH, homeDir string) string {
	extras := []string{
		"/opt/homebrew/bin",
		"/opt/homebrew/sbin",
		"/usr/local/bin",
		"/usr/local/sbin",
		"/usr/bin",
		"/bin",
		"/usr/sbin",
		"/sbin",
	}
	if strings.TrimSpace(homeDir) != "" {
		extras = append([]string{
			filepath.Join(homeDir, ".local", "bin"),
			filepath.Join(homeDir, "go", "bin"),
			filepath.Join(homeDir, ".cargo", "bin"),
		}, extras...)
	}

	seen := make(map[string]struct{})
	var merged []string
	add := func(dir string) {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			return
		}
		if _, ok := seen[dir]; ok {
			return
		}
		seen[dir] = struct{}{}
		merged = append(merged, dir)
	}

	for _, p := range filepath.SplitList(currentPATH) {
		add(p)
	}
	for _, p := range extras {
		add(p)
	}
	return strings.Join(merged, string(os.PathListSeparator))
}

// ReadLogs writes the last `lines` lines of logPath to out, and optionally follows new output until ctx is cancelled.
func ReadLogs(ctx context.Context, logPath string, lines int, follow bool, out io.Writer) error {
	if lines <= 0 {
		lines = DefaultLogLines
	}

	f, err := os.Open(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			fmt.Fprintf(out, "No daemon log file found yet at %s\n", logPath)
			return nil
		}
		return err
	}
	defer f.Close()

	// Collect last N lines in a ring buffer.
	ring := make([]string, 0, lines)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for sc.Scan() {
		if len(ring) < lines {
			ring = append(ring, sc.Text())
		} else {
			copy(ring, ring[1:])
			ring[len(ring)-1] = sc.Text()
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	for _, l := range ring {
		fmt.Fprintln(out, l)
	}

	if !follow {
		return nil
	}

	offset, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}

	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	buf := make([]byte, 8192)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			info, statErr := os.Stat(logPath)
			if statErr != nil {
				continue
			}
			// Handle log truncation or rotation cleanly.
			if info.Size() < offset {
				_ = f.Close()
				reopened, openErr := os.Open(logPath)
				if openErr != nil {
					continue
				}
				f = reopened
				offset = 0
			}
			if info.Size() == offset {
				continue
			}
			if _, seekErr := f.Seek(offset, io.SeekStart); seekErr != nil {
				continue
			}
			for {
				n, readErr := f.Read(buf)
				if n > 0 {
					_, _ = out.Write(buf[:n])
					offset += int64(n)
				}
				if readErr != nil {
					break
				}
			}
		}
	}
}
