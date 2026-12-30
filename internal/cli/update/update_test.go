package update_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"aptask/internal/cli/update"
)

func buildTestTarGz(t *testing.T, binaryName string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)

	hdr := &tar.Header{
		Name: binaryName,
		Mode: 0o755,
		Size: int64(len(content)),
	}
	if err := tw.WriteHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestResolveRepoPriorityAndNormalization(t *testing.T) {
	if got := update.ResolveRepo("https://github.com/org/fork.git", "env/repo", "build/repo"); got != "org/fork" {
		t.Fatalf("expected flag repo org/fork, got %q", got)
	}
	if got := update.ResolveRepo("", "git@github.com:team/aptask.git", "build/repo"); got != "team/aptask" {
		t.Fatalf("expected env repo team/aptask, got %q", got)
	}
	if got := update.ResolveRepo("", "", "example/aptask"); got != "example/aptask" {
		t.Fatalf("expected build repo example/aptask, got %q", got)
	}
	if got := update.ResolveRepo("", "", ""); got != "" {
		t.Fatalf("expected empty repo when unconfigured, got %q", got)
	}
}

func TestSelfUpdateCheckInstallAndChecksumGuard(t *testing.T) {
	newPayload := []byte("#!/bin/sh\necho aptask v0.1.2\n")
	archiveBytes := buildTestTarGz(t, "aptask", newPayload)
	sum := sha256.Sum256(archiveBytes)
	goodSHA := hex.EncodeToString(sum[:])

	badChecksum := false
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/example/aptask/releases/latest":
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprint(w, `{"tag_name":"v0.1.2"}`)
		case "/example/aptask/releases/download/v0.1.2/checksums.txt":
			sha := goodSHA
			if badChecksum {
				sha = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  aptask_0.1.2_darwin_arm64.tar.gz\n", sha)
		case "/example/aptask/releases/download/v0.1.2/aptask_0.1.2_darwin_arm64.tar.gz":
			_, _ = w.Write(archiveBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(ts.Close)

	execPath := filepath.Join(t.TempDir(), "aptask")
	origPayload := []byte("#!/bin/sh\necho aptask v0.1.1\n")
	if err := os.WriteFile(execPath, origPayload, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. CheckOnly detects update without modifying binary.
	res, err := update.Run(context.Background(), update.Options{
		CurrentVersion:  "0.1.1",
		Repo:            "example/aptask",
		CheckOnly:       true,
		ExecPath:        execPath,
		OS:              "darwin",
		Arch:            "arm64",
		APIBaseURL:      ts.URL,
		DownloadBaseURL: ts.URL,
	})
	if err != nil {
		t.Fatalf("CheckOnly failed: %v", err)
	}
	if !res.UpdateAvailable || res.Updated || res.TargetVersion != "0.1.2" {
		t.Fatalf("unexpected CheckOnly result: %+v", res)
	}
	gotBytes, _ := os.ReadFile(execPath)
	if !bytes.Equal(gotBytes, origPayload) {
		t.Fatalf("CheckOnly must not modify binary")
	}

	// 2. Checksum mismatch aborts cleanly without touching existing binary.
	badChecksum = true
	_, err = update.Run(context.Background(), update.Options{
		CurrentVersion:  "0.1.1",
		Repo:            "example/aptask",
		ExecPath:        execPath,
		OS:              "darwin",
		Arch:            "arm64",
		APIBaseURL:      ts.URL,
		DownloadBaseURL: ts.URL,
	})
	if err == nil || !strings.Contains(err.Error(), "checksum mismatch") {
		t.Fatalf("expected checksum mismatch error, got %v", err)
	}
	gotBytes, _ = os.ReadFile(execPath)
	if !bytes.Equal(gotBytes, origPayload) {
		t.Fatalf("checksum mismatch must preserve original binary")
	}

	// 3. Valid update replaces binary atomically.
	badChecksum = false
	res, err = update.Run(context.Background(), update.Options{
		CurrentVersion:  "0.1.1",
		Repo:            "example/aptask",
		ExecPath:        execPath,
		OS:              "darwin",
		Arch:            "arm64",
		APIBaseURL:      ts.URL,
		DownloadBaseURL: ts.URL,
	})
	if err != nil {
		t.Fatalf("Run update failed: %v", err)
	}
	if !res.Updated || res.TargetVersion != "0.1.2" {
		t.Fatalf("expected Updated=true, got %+v", res)
	}
	gotBytes, _ = os.ReadFile(execPath)
	if !bytes.Equal(gotBytes, newPayload) {
		t.Fatalf("binary content not updated: got %q", string(gotBytes))
	}

	// 4. Already up-to-date skips download unless --force is set.
	res, err = update.Run(context.Background(), update.Options{
		CurrentVersion:  "0.1.2",
		Repo:            "example/aptask",
		ExecPath:        execPath,
		OS:              "darwin",
		Arch:            "arm64",
		APIBaseURL:      ts.URL,
		DownloadBaseURL: ts.URL,
	})
	if err != nil {
		t.Fatalf("up-to-date check failed: %v", err)
	}
	if res.UpdateAvailable || res.Updated {
		t.Fatalf("expected no update needed for 0.1.2, got %+v", res)
	}

	// 5. Missing repo returns clear error.
	if _, err := update.Run(context.Background(), update.Options{CurrentVersion: "0.1.1"}); err == nil {
		t.Fatalf("expected error when release repo is empty")
	}
}
