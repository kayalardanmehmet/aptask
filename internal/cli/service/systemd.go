package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// SystemdManager manages the Linux user systemd service for `aptask daemon`.
type SystemdManager struct {
	opts     Options
	unitPath string
}

func NewSystemdManager(opts Options) *SystemdManager {
	cfgBase := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
	if cfgBase == "" {
		cfgBase = filepath.Join(opts.HomeDir, ".config")
	}
	unitPath := filepath.Join(cfgBase, "systemd", "user", SystemdUnitName)
	return &SystemdManager{
		opts:     opts,
		unitPath: unitPath,
	}
}

func (m *SystemdManager) ServicePath() string { return m.unitPath }
func (m *SystemdManager) LogPath() string     { return m.opts.LogPath }

// RenderSystemdUnit renders a Linux user-level systemd service unit for `aptask daemon`.
func RenderSystemdUnit(opts Options) string {
	var sb strings.Builder
	sb.WriteString("[Unit]\n")
	sb.WriteString("Description=aptask Autonomous AI Worker Daemon\n")
	sb.WriteString("After=network-online.target\n")
	sb.WriteString("Wants=network-online.target\n\n")

	sb.WriteString("[Service]\n")
	sb.WriteString("Type=simple\n")
	sb.WriteString(fmt.Sprintf("ExecStart=%s daemon\n", quoteSystemdArg(opts.BinaryPath)))
	if strings.TrimSpace(opts.HomeDir) != "" {
		sb.WriteString(fmt.Sprintf("WorkingDirectory=%s\n", opts.HomeDir))
	}
	sb.WriteString("Restart=on-failure\n")
	sb.WriteString("RestartSec=5\n")
	if strings.TrimSpace(opts.EnvPATH) != "" {
		sb.WriteString(fmt.Sprintf("Environment=%q\n", "PATH="+opts.EnvPATH))
	}
	if strings.TrimSpace(opts.HomeDir) != "" {
		sb.WriteString(fmt.Sprintf("Environment=%q\n", "HOME="+opts.HomeDir))
	}
	if strings.TrimSpace(opts.ConfigPath) != "" {
		sb.WriteString(fmt.Sprintf("Environment=%q\n", "APTASK_CONFIG_PATH="+opts.ConfigPath))
	}
	if strings.TrimSpace(opts.LogPath) != "" {
		sb.WriteString(fmt.Sprintf("StandardOutput=append:%s\n", opts.LogPath))
		sb.WriteString(fmt.Sprintf("StandardError=append:%s\n", opts.LogPath))
	}

	sb.WriteString("\n[Install]\n")
	sb.WriteString("WantedBy=default.target\n")
	return sb.String()
}

func quoteSystemdArg(s string) string {
	if strings.ContainsAny(s, " \t\"\\") {
		return strconv.Quote(s)
	}
	return s
}

func (m *SystemdManager) Install(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(m.unitPath), 0o755); err != nil {
		return fmt.Errorf("create systemd user dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(m.opts.LogPath), 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}

	content := RenderSystemdUnit(m.opts)
	if err := os.WriteFile(m.unitPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write systemd unit: %w", err)
	}

	if out, err := runSystemctl(ctx, "--user", "daemon-reload"); err != nil {
		return fmt.Errorf("systemctl daemon-reload failed: %w (%s)", err, strings.TrimSpace(out))
	}
	if out, err := runSystemctl(ctx, "--user", "enable", "--now", SystemdUnitName); err != nil {
		return fmt.Errorf("systemctl enable --now failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *SystemdManager) Uninstall(ctx context.Context) error {
	_, _ = runSystemctl(ctx, "--user", "disable", "--now", SystemdUnitName)
	if err := os.Remove(m.unitPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove systemd unit: %w", err)
	}
	_, _ = runSystemctl(ctx, "--user", "daemon-reload")
	return nil
}

func (m *SystemdManager) Start(ctx context.Context) error {
	if _, err := os.Stat(m.unitPath); errors.Is(err, os.ErrNotExist) {
		return errors.New("service is not installed — run 'aptask service install' first")
	}
	if out, err := runSystemctl(ctx, "--user", "start", SystemdUnitName); err != nil {
		return fmt.Errorf("systemctl start failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *SystemdManager) Stop(ctx context.Context) error {
	if out, err := runSystemctl(ctx, "--user", "stop", SystemdUnitName); err != nil {
		return fmt.Errorf("systemctl stop failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *SystemdManager) Restart(ctx context.Context) error {
	if _, err := os.Stat(m.unitPath); errors.Is(err, os.ErrNotExist) {
		return errors.New("service is not installed — run 'aptask service install' first")
	}
	if out, err := runSystemctl(ctx, "--user", "restart", SystemdUnitName); err != nil {
		return fmt.Errorf("systemctl restart failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *SystemdManager) Status(ctx context.Context) (StatusInfo, error) {
	info := StatusInfo{
		Platform:    "linux (systemd --user)",
		ServicePath: m.unitPath,
		LogPath:     m.opts.LogPath,
	}
	if _, err := os.Stat(m.unitPath); err == nil {
		info.Installed = true
	}

	out, err := runSystemctl(ctx, "--user", "show", SystemdUnitName,
		"--property=ActiveState,SubState,MainPID", "--no-pager")
	if err != nil {
		if info.Installed {
			info.Detail = "installed (unknown state)"
		} else {
			info.Detail = "not installed"
		}
		return info, nil
	}

	var activeState, subState string
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "ActiveState":
			activeState = v
		case "SubState":
			subState = v
		case "MainPID":
			if pid, convErr := strconv.Atoi(v); convErr == nil {
				info.PID = pid
			}
		}
	}

	info.Running = activeState == "active"
	if activeState != "" && subState != "" {
		info.Detail = fmt.Sprintf("%s (%s)", activeState, subState)
	} else if activeState != "" {
		info.Detail = activeState
	}
	return info, nil
}

func runSystemctl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "systemctl", args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}
