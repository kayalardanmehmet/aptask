package service_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"aptask/internal/cli/service"
)

func TestBuildServicePATH(t *testing.T) {
	got := service.BuildServicePATH("/custom/bin:/usr/bin:/custom/bin", "/Users/dev")
	parts := filepath.SplitList(got)

	if parts[0] != "/custom/bin" {
		t.Fatalf("expected user PATH order preserved, got %v", parts)
	}
	seen := map[string]int{}
	for _, p := range parts {
		seen[p]++
		if seen[p] > 1 {
			t.Fatalf("duplicate PATH entry %q in %q", p, got)
		}
	}
	for _, required := range []string{"/opt/homebrew/bin", "/Users/dev/.local/bin", "/Users/dev/go/bin"} {
		if seen[required] == 0 {
			t.Fatalf("expected %q in service PATH %q", required, got)
		}
	}
}

func TestRenderLaunchdPlist(t *testing.T) {
	plist := service.RenderLaunchdPlist(service.Options{
		BinaryPath: "/Users/dev/.local/bin/aptask",
		ConfigPath: "/tmp/cfg&test/config.json",
		LogPath:    "/Users/dev/.aptask/logs/daemon.log",
		HomeDir:    "/Users/dev",
		EnvPATH:    "/Users/dev/.local/bin:/opt/homebrew/bin:/usr/bin",
	})

	// Validate well-formed XML.
	dec := xml.NewDecoder(strings.NewReader(plist))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("generated launchd plist is not valid XML: %v\n%s", err, plist)
		}
	}

	for _, want := range []string{
		service.LaunchdLabel,
		"<string>/Users/dev/.local/bin/aptask</string>",
		"<string>daemon</string>",
		"<key>KeepAlive</key>",
		"<key>APTASK_CONFIG_PATH</key>",
		"/tmp/cfg&amp;test/config.json",
		"/Users/dev/.aptask/logs/daemon.log",
	} {
		if !strings.Contains(plist, want) {
			t.Fatalf("launchd plist missing %q:\n%s", want, plist)
		}
	}
}

func TestRenderSystemdUnit(t *testing.T) {
	unit := service.RenderSystemdUnit(service.Options{
		BinaryPath: "/home/dev/my bin/aptask",
		ConfigPath: "/home/dev/.config/aptask/config.json",
		LogPath:    "/home/dev/.aptask/logs/daemon.log",
		HomeDir:    "/home/dev",
		EnvPATH:    "/home/dev/.local/bin:/usr/local/bin:/usr/bin",
	})

	for _, want := range []string{
		"[Unit]",
		"[Service]",
		"[Install]",
		`ExecStart="/home/dev/my bin/aptask" daemon`,
		"Restart=on-failure",
		"StandardOutput=append:/home/dev/.aptask/logs/daemon.log",
		`Environment="APTASK_CONFIG_PATH=/home/dev/.config/aptask/config.json"`,
		"WantedBy=default.target",
	} {
		if !strings.Contains(unit, want) {
			t.Fatalf("systemd unit missing %q:\n%s", want, unit)
		}
	}
}

func TestReadLogsTailAndFollow(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "daemon.log")
	content := "line-1\nline-2\nline-3\nline-4\nline-5\n"
	if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := service.ReadLogs(context.Background(), logPath, 2, false, &buf); err != nil {
		t.Fatalf("ReadLogs tail failed: %v", err)
	}
	if buf.String() != "line-4\nline-5\n" {
		t.Fatalf("expected last 2 lines, got %q", buf.String())
	}

	// Follow mode captures newly appended lines until cancelled.
	ctx, cancel := context.WithCancel(context.Background())
	var followBuf bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- service.ReadLogs(ctx, logPath, 1, true, &followBuf)
	}()

	time.Sleep(150 * time.Millisecond)
	f, err := os.OpenFile(logPath, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString("line-6-live\n")
	_ = f.Close()

	time.Sleep(400 * time.Millisecond)
	cancel()

	if err := <-done; err != nil {
		t.Fatalf("ReadLogs follow failed: %v", err)
	}
	if !strings.Contains(followBuf.String(), "line-6-live") {
		t.Fatalf("expected followed line in output, got %q", followBuf.String())
	}
}
