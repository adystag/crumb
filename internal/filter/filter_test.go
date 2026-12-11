package filter_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/adystag/crumb/internal/filter"
)

func TestMatcherPathSegmentPrefixAndExpansion(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()

	m, err := filter.New(filter.Options{
		ConfigExemptPaths:  []string{"~/.local/bin", "/opt/exact/tool"},
		ConfigIgnoredPaths: []string{"/usr/sbin", "/nonexistent/portable"},
		CLIExemptPaths:     []string{"rel/bin"},
		HomeDir:            home,
		WorkingDir:         cwd,
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	tests := []struct {
		path       string
		wantExempt bool
		wantIgnore bool
	}{
		{path: filepath.Join(home, ".local/bin"), wantExempt: true},
		{path: filepath.Join(home, ".local/bin/rg"), wantExempt: true},
		{path: filepath.Join(home, ".local/bin/sub/tool"), wantExempt: true},
		{path: filepath.Join(home, ".local/bin2/rg"), wantExempt: false},
		{path: "/opt/exact/tool", wantExempt: true},
		{path: "/opt/exact/tool2", wantExempt: false},
		{path: filepath.Join(cwd, "rel/bin/mycli"), wantExempt: true},
		{path: "/usr/sbin/iptables", wantIgnore: true},
		{path: "/usr/sbin2/iptables", wantIgnore: false},
		{path: "/nonexistent/portable/foo", wantIgnore: true},
		{path: "", wantExempt: false, wantIgnore: false},
	}

	for _, tc := range tests {
		if got := m.IsExemptPath(tc.path); got != tc.wantExempt {
			t.Errorf("IsExemptPath(%q) = %v, want %v", tc.path, got, tc.wantExempt)
		}
		if got := m.IsIgnored(tc.path); got != tc.wantIgnore {
			t.Errorf("IsIgnored(%q) = %v, want %v", tc.path, got, tc.wantIgnore)
		}
	}
}

func TestMatcherRejectsRelativeConfigPaths(t *testing.T) {
	for _, tc := range []struct {
		name string
		opts filter.Options
	}{
		{name: "relative config exempt", opts: filter.Options{ConfigExemptPaths: []string{"./bin"}}},
		{name: "relative config ignored", opts: filter.Options{ConfigIgnoredPaths: []string{"usr/sbin"}}},
		{name: "empty config path", opts: filter.Options{ConfigExemptPaths: []string{""}}},
		{name: "empty CLI path", opts: filter.Options{CLIIgnoredPaths: []string{""}}},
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

	// Rule configured via symlinked directory alias /bin ignores /usr/bin/ls,
	// and rule on /opt does NOT match ~/.local/bin/fd -> /opt/fd/bin/fd.
	m, err := filter.New(filter.Options{
		ConfigIgnoredPaths: []string{aliasBin, filepath.Join(root, "opt")},
		ConfigExemptPaths:  []string{localBin},
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	if !m.IsIgnored(lsPath) {
		t.Errorf("IsIgnored(%q) = false, want true via directory alias %q", lsPath, aliasBin)
	}
	if !m.IsIgnored(filepath.Join(aliasBin, "ls")) {
		t.Errorf("IsIgnored(%q) = false, want true", filepath.Join(aliasBin, "ls"))
	}
	if m.IsIgnored(localFd) {
		t.Errorf("IsIgnored(%q) = true, must NOT chase binary symlink to /opt", localFd)
	}
	if !m.IsExemptPath(localFd) {
		t.Errorf("IsExemptPath(%q) = false, want true under %q", localFd, localBin)
	}
}

func TestMatcherPrecedenceAndConflicts(t *testing.T) {
	t.Run("longest path-segment prefix wins", func(t *testing.T) {
		m, err := filter.New(filter.Options{
			ConfigIgnoredPaths: []string{"/opt", "/home/u/.local/bin/noisy"},
			ConfigExemptPaths:  []string{"/opt/custom/bin", "/home/u/.local/bin"},
		})
		if err != nil {
			t.Fatalf("filter.New() error: %v", err)
		}

		if !m.IsIgnored("/opt/other/tool") {
			t.Errorf("expected /opt/other/tool to be ignored")
		}
		if m.IsIgnored("/opt/custom/bin/tool") || !m.IsExemptPath("/opt/custom/bin/tool") {
			t.Errorf("expected /opt/custom/bin/tool to be exempt over /opt ignore")
		}
		if m.IsIgnored("/home/u/.local/bin/ok") || !m.IsExemptPath("/home/u/.local/bin/ok") {
			t.Errorf("expected /home/u/.local/bin/ok to be exempt")
		}
		if !m.IsIgnored("/home/u/.local/bin/noisy/tool") || m.IsExemptPath("/home/u/.local/bin/noisy/tool") {
			t.Errorf("expected /home/u/.local/bin/noisy/tool to be ignored over ~/.local/bin exempt")
		}
		if m.ShouldSkipDir("/home/u/.local/bin") {
			t.Errorf("ShouldSkipDir(/home/u/.local/bin) = true, want false")
		}
		if !m.ShouldSkipDir("/opt/other") {
			t.Errorf("ShouldSkipDir(/opt/other) = false, want true")
		}
		if m.ShouldSkipDir("/opt") {
			t.Errorf("ShouldSkipDir(/opt) = true, want false because /opt/custom/bin is exempt underneath")
		}
	})

	t.Run("same-layer exact conflicts fail fast including directory aliases", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "usr", "bin")
		aliasDir := filepath.Join(root, "bin")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, aliasDir); err != nil {
			t.Fatal(err)
		}

		for _, tc := range []struct {
			name string
			opts filter.Options
		}{
			{
				name: "config conflict",
				opts: filter.Options{
					ConfigExemptPaths:  []string{"/usr/local/bin"},
					ConfigIgnoredPaths: []string{"/usr/local/bin/"},
				},
			},
			{
				name: "config alias conflict",
				opts: filter.Options{
					ConfigExemptPaths:  []string{aliasDir},
					ConfigIgnoredPaths: []string{realDir},
				},
			},
			{
				name: "cli conflict",
				opts: filter.Options{
					CLIExemptPaths:  []string{"/tmp/x"},
					CLIIgnoredPaths: []string{"/tmp/x"},
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				_, err := filter.New(tc.opts)
				if !errors.Is(err, filter.ErrConflict) {
					t.Fatalf("filter.New() err = %v, want ErrConflict", err)
				}
			})
		}
	})

	t.Run("CLI overrides config on exact same normalized path", func(t *testing.T) {
		m, err := filter.New(filter.Options{
			ConfigExemptPaths:  []string{"/opt/a"},
			ConfigIgnoredPaths: []string{"/opt/b"},
			CLIIgnoredPaths:    []string{"/opt/a"},
			CLIExemptPaths:     []string{"/opt/b"},
		})
		if err != nil {
			t.Fatalf("filter.New() error: %v", err)
		}
		if !m.IsIgnored("/opt/a/tool") || m.IsExemptPath("/opt/a/tool") {
			t.Errorf("CLI --ignore-path should override config exempt_paths on /opt/a")
		}
		if m.IsIgnored("/opt/b/tool") || !m.IsExemptPath("/opt/b/tool") {
			t.Errorf("CLI --exempt-path should override config ignored_paths on /opt/b")
		}
	})

	t.Run("exempt_sources is overridden by ignored_paths", func(t *testing.T) {
		m, err := filter.New(filter.Options{
			ConfigIgnoredPaths: []string{"/home/u/.nvm/versions/node/v20/bin"},
			ExemptSources:      []string{"nvm", "flatpak"},
		})
		if err != nil {
			t.Fatalf("filter.New() error: %v", err)
		}
		if !m.IsExempt("flatpak", "") {
			t.Errorf("flatpak should be exempt")
		}
		if !m.IsExempt("nvm", "/home/u/.nvm/versions/node/v22/bin/node") {
			t.Errorf("nvm v22 should be exempt via exempt_sources")
		}
		if m.IsExempt("nvm", "/home/u/.nvm/versions/node/v20/bin/node") {
			t.Errorf("nvm v20 under ignored_paths must NOT be exempt")
		}
	})
}
