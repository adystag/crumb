package filter_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/adystag/crumb/internal/filter"
)

func TestMatcherPathSegmentPrefixAndExpansion(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()

	m, err := filter.New(filter.Options{
		ConfigExemptPaths: []string{"~/.local/bin", "/opt/exact/tool", "/nonexistent/portable"},
		CLIExemptPaths:    []string{"rel/bin"},
		HomeDir:           home,
		WorkingDir:        cwd,
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	tests := []struct {
		path       string
		wantExempt bool
	}{
		{path: filepath.Join(home, ".local/bin"), wantExempt: true},
		{path: filepath.Join(home, ".local/bin/rg"), wantExempt: true},
		{path: filepath.Join(home, ".local/bin/sub/tool"), wantExempt: true},
		{path: filepath.Join(home, ".local/bin2/rg"), wantExempt: false},
		{path: "/opt/exact/tool", wantExempt: true},
		{path: "/opt/exact/tool2", wantExempt: false},
		{path: filepath.Join(cwd, "rel/bin/mycli"), wantExempt: true},
		{path: "/nonexistent/portable/foo", wantExempt: true},
		{path: "", wantExempt: false},
	}

	for _, tc := range tests {
		if got := m.IsExemptPath(tc.path); got != tc.wantExempt {
			t.Errorf("IsExemptPath(%q) = %v, want %v", tc.path, got, tc.wantExempt)
		}
	}
}

func TestMatcherRejectsRelativeConfigPathsAndEmptyRules(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts filter.Options
	}{
		{name: "relative config exempt", opts: filter.Options{ConfigExemptPaths: []string{"./bin"}}},
		{name: "empty config path", opts: filter.Options{ConfigExemptPaths: []string{""}}},
		{name: "empty CLI path", opts: filter.Options{CLIExemptPaths: []string{""}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := filter.New(tc.opts); err == nil {
				t.Fatalf("filter.New() = nil error, want error")
			}
		})
	}
}

func TestMatcherSymlinkDirectoryAliasesWithoutChasingBinarySymlinks(t *testing.T) {
	root := t.TempDir()
	realUsrBin := filepath.Join(root, "usr", "bin")
	aliasBin := filepath.Join(root, "bin")
	localBin := filepath.Join(root, "home", ".local", "bin")
	optToolDir := filepath.Join(root, "opt", "fd", "bin")

	for _, d := range []string{realUsrBin, localBin, optToolDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(realUsrBin, aliasBin); err != nil {
		t.Fatal(err)
	}

	lsPath := filepath.Join(realUsrBin, "ls")
	if err := os.WriteFile(lsPath, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	optFd := filepath.Join(optToolDir, "fd")
	if err := os.WriteFile(optFd, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	localFd := filepath.Join(localBin, "fd")
	if err := os.Symlink(optFd, localFd); err != nil {
		t.Fatal(err)
	}

	// Rule configured via symlinked directory alias /bin matches /usr/bin/ls,
	// and rule on /opt does NOT match ~/.local/bin/fd -> /opt/fd/bin/fd.
	m, err := filter.New(filter.Options{
		ConfigExemptPaths: []string{aliasBin, filepath.Join(root, "opt")},
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	if !m.IsExemptPath(lsPath) {
		t.Errorf("IsExemptPath(%q) = false, want true via directory alias %q", lsPath, aliasBin)
	}
	if !m.IsExemptPath(filepath.Join(aliasBin, "ls")) {
		t.Errorf("IsExemptPath(%q) = false, want true", filepath.Join(aliasBin, "ls"))
	}
	if m.IsExemptPath(localFd) {
		t.Errorf("IsExemptPath(%q) = true, must NOT chase binary symlink to /opt", localFd)
	}
}

func TestMatcherExemptSources(t *testing.T) {
	m, err := filter.New(filter.Options{
		ConfigExemptPaths: []string{"/home/u/.local/bin"},
		ExemptSources:     []string{"nvm", "flatpak"},
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	tests := []struct {
		name   string
		source string
		path   string
		want   bool
	}{
		{name: "pathless exempt source flatpak", source: "flatpak", path: "", want: true},
		{name: "exempt source nvm", source: "nvm", path: "/home/u/.nvm/versions/node/v22.14.0", want: true},
		{name: "exempt path under non-exempt source", source: "path", path: "/home/u/.local/bin/fd", want: true},
		{name: "non-exempt path and source", source: "path", path: "/usr/bin/ls", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := m.IsExempt(tc.source, tc.path); got != tc.want {
				t.Errorf("IsExempt(%q, %q) = %v, want %v", tc.source, tc.path, got, tc.want)
			}
		})
	}
}
