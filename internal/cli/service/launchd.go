package service

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// LaunchdManager manages the macOS user LaunchAgent for `aptask daemon`.
type LaunchdManager struct {
	opts      Options
	plistPath string
	uid       int
}

func NewLaunchdManager(opts Options) *LaunchdManager {
	plistPath := filepath.Join(opts.HomeDir, "Library", "LaunchAgents", LaunchdLabel+".plist")
	return &LaunchdManager{
		opts:      opts,
		plistPath: plistPath,
		uid:       os.Getuid(),
	}
}

func (m *LaunchdManager) ServicePath() string { return m.plistPath }
func (m *LaunchdManager) LogPath() string     { return m.opts.LogPath }

func (m *LaunchdManager) domainTarget() string {
	return fmt.Sprintf("gui/%d", m.uid)
}

func (m *LaunchdManager) serviceTarget() string {
	return fmt.Sprintf("gui/%d/%s", m.uid, LaunchdLabel)
}

// RenderLaunchdPlist renders a valid macOS LaunchAgent XML property list for `aptask daemon`.
func RenderLaunchdPlist(opts Options) string {
	var sb strings.Builder
	sb.WriteString(`<?xml version="1.0" encoding="UTF-8"?>` + "\n")
	sb.WriteString(`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` + "\n")
	sb.WriteString(`<plist version="1.0">` + "\n")
	sb.WriteString("<dict>\n")
	sb.WriteString("\t<key>Label</key>\n")
	sb.WriteString("\t<string>" + xmlEscape(LaunchdLabel) + "</string>\n")

	sb.WriteString("\t<key>ProgramArguments</key>\n")
	sb.WriteString("\t<array>\n")
	sb.WriteString("\t\t<string>" + xmlEscape(opts.BinaryPath) + "</string>\n")
	sb.WriteString("\t\t<string>daemon</string>\n")
	sb.WriteString("\t</array>\n")

	sb.WriteString("\t<key>RunAtLoad</key>\n")
	sb.WriteString("\t<true/>\n")

	sb.WriteString("\t<key>KeepAlive</key>\n")
	sb.WriteString("\t<dict>\n")
	sb.WriteString("\t\t<key>SuccessfulExit</key>\n")
	sb.WriteString("\t\t<false/>\n")
	sb.WriteString("\t</dict>\n")

	sb.WriteString("\t<key>ThrottleInterval</key>\n")
	sb.WriteString("\t<integer>5</integer>\n")

	if strings.TrimSpace(opts.HomeDir) != "" {
		sb.WriteString("\t<key>WorkingDirectory</key>\n")
		sb.WriteString("\t<string>" + xmlEscape(opts.HomeDir) + "</string>\n")
	}

	if strings.TrimSpace(opts.LogPath) != "" {
		sb.WriteString("\t<key>StandardOutPath</key>\n")
		sb.WriteString("\t<string>" + xmlEscape(opts.LogPath) + "</string>\n")
		sb.WriteString("\t<key>StandardErrorPath</key>\n")
		sb.WriteString("\t<string>" + xmlEscape(opts.LogPath) + "</string>\n")
	}

	sb.WriteString("\t<key>EnvironmentVariables</key>\n")
	sb.WriteString("\t<dict>\n")
	if strings.TrimSpace(opts.EnvPATH) != "" {
		sb.WriteString("\t\t<key>PATH</key>\n")
		sb.WriteString("\t\t<string>" + xmlEscape(opts.EnvPATH) + "</string>\n")
	}
	if strings.TrimSpace(opts.HomeDir) != "" {
		sb.WriteString("\t\t<key>HOME</key>\n")
		sb.WriteString("\t\t<string>" + xmlEscape(opts.HomeDir) + "</string>\n")
	}
	if strings.TrimSpace(opts.ConfigPath) != "" {
		sb.WriteString("\t\t<key>APTASK_CONFIG_PATH</key>\n")
		sb.WriteString("\t\t<string>" + xmlEscape(opts.ConfigPath) + "</string>\n")
	}
	sb.WriteString("\t</dict>\n")

	sb.WriteString("</dict>\n")
	sb.WriteString("</plist>\n")
	return sb.String()
}

func (m *LaunchdManager) Install(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(m.plistPath), 0o755); err != nil {
		return fmt.Errorf("create LaunchAgents dir: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(m.opts.LogPath), 0o755); err != nil {
		return fmt.Errorf("create log dir: %w", err)
	}

	// Unload any previously registered instance first (ignore if not currently loaded).
	_, _ = runLaunchctl(ctx, "bootout", m.serviceTarget())

	content := RenderLaunchdPlist(m.opts)
	if err := os.WriteFile(m.plistPath, []byte(content), 0o644); err != nil {
		return fmt.Errorf("write launchd plist: %w", err)
	}

	if out, err := runLaunchctl(ctx, "bootstrap", m.domainTarget(), m.plistPath); err != nil {
		// Fallback for older macOS environments.
		if _, loadErr := runLaunchctl(ctx, "load", "-w", m.plistPath); loadErr != nil {
			return fmt.Errorf("launchctl bootstrap failed: %w (%s)", err, strings.TrimSpace(out))
		}
	}
	return nil
}

func (m *LaunchdManager) Uninstall(ctx context.Context) error {
	_, _ = runLaunchctl(ctx, "bootout", m.serviceTarget())
	if err := os.Remove(m.plistPath); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove launchd plist: %w", err)
	}
	return nil
}

func (m *LaunchdManager) Start(ctx context.Context) error {
	if _, err := os.Stat(m.plistPath); errors.Is(err, os.ErrNotExist) {
		return errors.New("service is not installed — run 'aptask service install' first")
	}
	if _, err := runLaunchctl(ctx, "print", m.serviceTarget()); err != nil {
		if out, err := runLaunchctl(ctx, "bootstrap", m.domainTarget(), m.plistPath); err != nil {
			return fmt.Errorf("launchctl bootstrap failed: %w (%s)", err, strings.TrimSpace(out))
		}
	}
	if out, err := runLaunchctl(ctx, "kickstart", m.serviceTarget()); err != nil {
		return fmt.Errorf("launchctl kickstart failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *LaunchdManager) Stop(ctx context.Context) error {
	if out, err := runLaunchctl(ctx, "bootout", m.serviceTarget()); err != nil {
		if strings.Contains(out, "Could not find service") || strings.Contains(out, "No such process") {
			return nil
		}
		return fmt.Errorf("launchctl bootout failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

func (m *LaunchdManager) Restart(ctx context.Context) error {
	if _, err := os.Stat(m.plistPath); errors.Is(err, os.ErrNotExist) {
		return errors.New("service is not installed — run 'aptask service install' first")
	}
	if _, err := runLaunchctl(ctx, "print", m.serviceTarget()); err != nil {
		return m.Start(ctx)
	}
	if out, err := runLaunchctl(ctx, "kickstart", "-k", m.serviceTarget()); err != nil {
		return fmt.Errorf("launchctl kickstart -k failed: %w (%s)", err, strings.TrimSpace(out))
	}
	return nil
}

var (
	launchdPIDRe   = regexp.MustCompile(`(?m)^\s*pid\s*=\s*(\d+)`)
	launchdStateRe = regexp.MustCompile(`(?m)^\s*state\s*=\s*(\S+)`)
)

func (m *LaunchdManager) Status(ctx context.Context) (StatusInfo, error) {
	info := StatusInfo{
		Platform:    "macos (launchd)",
		ServicePath: m.plistPath,
		LogPath:     m.opts.LogPath,
	}
	if _, err := os.Stat(m.plistPath); err == nil {
		info.Installed = true
	}

	out, err := runLaunchctl(ctx, "print", m.serviceTarget())
	if err != nil {
		if info.Installed {
			info.Detail = "installed (stopped)"
		} else {
			info.Detail = "not installed"
		}
		return info, nil
	}

	state := ""
	if match := launchdStateRe.FindStringSubmatch(out); len(match) == 2 {
		state = match[1]
	}
	if match := launchdPIDRe.FindStringSubmatch(out); len(match) == 2 {
		if pid, convErr := strconv.Atoi(match[1]); convErr == nil {
			info.PID = pid
		}
	}
	info.Running = state == "running" || info.PID > 0
	if state != "" {
		info.Detail = state
	} else if info.Running {
		info.Detail = "running"
	} else {
		info.Detail = "loaded"
	}
	return info, nil
}

func runLaunchctl(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "launchctl", args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	return buf.String(), err
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}
