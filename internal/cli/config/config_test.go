package config

import (
	"path/filepath"
	"testing"
)

func TestDetectMacOSTCCFolder(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "Users", "alice")

	tests := []struct {
		name string
		path string
		want string
	}{
		{
			name: "desktop root",
			path: filepath.Join(home, "Desktop"),
			want: "Desktop",
		},
		{
			name: "nested under desktop",
			path: filepath.Join(home, "Desktop", "personal", "kuyum"),
			want: "Desktop",
		},
		{
			name: "nested under documents",
			path: filepath.Join(home, "Documents", "work", "api"),
			want: "Documents",
		},
		{
			name: "nested under downloads",
			path: filepath.Join(home, "Downloads", "repo"),
			want: "Downloads",
		},
		{
			name: "prefix lookalike Desktop2 is not protected",
			path: filepath.Join(home, "Desktop2", "repo"),
			want: "",
		},
		{
			name: "dev folder is not protected",
			path: filepath.Join(home, "dev", "aptask"),
			want: "",
		},
		{
			name: "outside home is not protected",
			path: filepath.Join(string(filepath.Separator), "tmp", "Desktop", "repo"),
			want: "",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := DetectMacOSTCCFolder(tc.path, home); got != tc.want {
				t.Fatalf("DetectMacOSTCCFolder(%q, %q) = %q, want %q", tc.path, home, got, tc.want)
			}
		})
	}
}
