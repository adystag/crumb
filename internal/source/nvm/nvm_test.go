package nvm_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/adystag/crumb/internal/filter"
	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
	"github.com/adystag/crumb/internal/source/nvm"
)

func TestResolveRootOrderAndUnavailable(t *testing.T) {
	t.Run("returns ErrUnavailable when no nvm root exists", func(t *testing.T) {
		home := t.TempDir()
		xdg := t.TempDir()
		var warnings []string

		src := nvm.New(nvm.Options{
			XDGConfigHome: xdg,
			HomeDir:       home,
			Warn:          func(msg string) { warnings = append(warnings, msg) },
		})

		if src.Name() != "nvm" {
			t.Fatalf("Name() = %q, want %q", src.Name(), "nvm")
		}
		if owned := src.OwnedPaths(); len(owned) != 0 {
			t.Errorf("OwnedPaths() = %v, want empty when unavailable", owned)
		}

		entries, err := src.Discover(t.Context())
		if !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("Discover() err = %v, want source.ErrUnavailable", err)
		}
		if len(entries) != 0 {
			t.Errorf("Discover() entries = %v, want empty", entries)
		}
		if len(warnings) != 0 {
			t.Errorf("Discover() warnings = %v, want none", warnings)
		}
	})

	t.Run("explicit missing NVM_DIR returns ErrUnavailable without falling back", func(t *testing.T) {
		home := t.TempDir()
		if err := os.MkdirAll(filepath.Join(home, ".nvm"), 0o755); err != nil {
			t.Fatal(err)
		}

		src := nvm.New(nvm.Options{
			NVMDir:  filepath.Join(t.TempDir(), "missing") + "///",
			HomeDir: home,
		})
		if owned := src.OwnedPaths(); len(owned) != 0 {
			t.Errorf("OwnedPaths() = %v, want empty", owned)
		}
		if _, err := src.Discover(t.Context()); !errors.Is(err, source.ErrUnavailable) {
			t.Fatalf("Discover() err = %v, want source.ErrUnavailable", err)
		}
	})

	t.Run("resolution order NVM_DIR -> XDG_CONFIG_HOME/nvm -> ~/.config/nvm -> ~/.nvm", func(t *testing.T) {
		home := t.TempDir()
		xdg := t.TempDir()
		explicit := filepath.Join(t.TempDir(), "custom-nvm")

		legacyDir := filepath.Join(home, ".nvm")
		dotConfigDir := filepath.Join(home, ".config", "nvm")
		xdgDir := filepath.Join(xdg, "nvm")

		for _, d := range []string{legacyDir, dotConfigDir, xdgDir, explicit} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		// 1. Explicit NVM_DIR with trailing slashes wins over all others.
		s1 := nvm.New(nvm.Options{
			NVMDir:        explicit + "///",
			XDGConfigHome: xdg,
			HomeDir:       home,
		})
		if got := s1.OwnedPaths(); len(got) != 1 || got[0] != explicit {
			t.Errorf("step 1 OwnedPaths() = %v, want [%s]", got, explicit)
		}

		// 2. XDG_CONFIG_HOME/nvm wins over ~/.config/nvm and ~/.nvm.
		s2 := nvm.New(nvm.Options{
			XDGConfigHome: xdg,
			HomeDir:       home,
		})
		if got := s2.OwnedPaths(); len(got) != 1 || got[0] != xdgDir {
			t.Errorf("step 2 OwnedPaths() = %v, want [%s]", got, xdgDir)
		}

		// 3. ~/.config/nvm wins when XDG_CONFIG_HOME is empty or lacks nvm/.
		s3 := nvm.New(nvm.Options{
			XDGConfigHome: t.TempDir(),
			HomeDir:       home,
		})
		if got := s3.OwnedPaths(); len(got) != 1 || got[0] != dotConfigDir {
			t.Errorf("step 3 OwnedPaths() = %v, want [%s]", got, dotConfigDir)
		}

		// 4. ~/.nvm used when ~/.config/nvm does not exist.
		if err := os.RemoveAll(dotConfigDir); err != nil {
			t.Fatal(err)
		}
		s4 := nvm.New(nvm.Options{
			HomeDir: home,
		})
		if got := s4.OwnedPaths(); len(got) != 1 || got[0] != legacyDir {
			t.Errorf("step 4 OwnedPaths() = %v, want [%s]", got, legacyDir)
		}
	})
}

func writeExec(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatal(err)
	}
}

func TestDiscoverMultiVersionAndSkipLegacy(t *testing.T) {
	root := t.TempDir()
	realNVM := filepath.Join(root, "real-nvm")
	linkNVM := filepath.Join(root, "nvm-link")
	if err := os.MkdirAll(realNVM, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realNVM, linkNVM); err != nil {
		t.Fatal(err)
	}

	// Modern Node v22.14.0 (bundled node + npm symlink + global tsc symlink)
	v22Dir := filepath.Join(realNVM, "versions", "node", "v22.14.0")
	v22Bin := filepath.Join(v22Dir, "bin")
	writeExec(t, filepath.Join(v22Bin, "node"), 0o755)
	npmTarget := filepath.Join(v22Dir, "lib", "node_modules", "npm", "bin", "npm-cli.js")
	writeExec(t, npmTarget, 0o755)
	if err := os.Symlink("../lib/node_modules/npm/bin/npm-cli.js", filepath.Join(v22Bin, "npm")); err != nil {
		t.Fatal(err)
	}
	tscTarget := filepath.Join(v22Dir, "lib", "node_modules", "typescript", "bin", "tsc")
	writeExec(t, tscTarget, 0o755)
	if err := os.Symlink("../lib/node_modules/typescript/bin/tsc", filepath.Join(v22Bin, "tsc")); err != nil {
		t.Fatal(err)
	}
	// Non-executable and dangling symlink inside v22/bin must be skipped.
	writeExec(t, filepath.Join(v22Bin, "README"), 0o644)
	if err := os.Symlink("../lib/node_modules/missing/cli.js", filepath.Join(v22Bin, "broken")); err != nil {
		t.Fatal(err)
	}

	// Inactive Node v20.11.1
	v20Dir := filepath.Join(realNVM, "versions", "node", "v20.11.1")
	v20Bin := filepath.Join(v20Dir, "bin")
	writeExec(t, filepath.Join(v20Bin, "node"), 0o755)
	eslintTarget := filepath.Join(v20Dir, "lib", "node_modules", "eslint", "bin", "eslint.js")
	writeExec(t, eslintTarget, 0o755)
	if err := os.Symlink("../lib/node_modules/eslint/bin/eslint.js", filepath.Join(v20Bin, "eslint")); err != nil {
		t.Fatal(err)
	}

	// Optional $NVM_DIR/current symlink must not cause duplicate entries.
	if err := os.Symlink(v22Dir, filepath.Join(realNVM, "current")); err != nil {
		t.Fatal(err)
	}

	// Legacy Node < v0.12.0 and io.js layouts MUST be skipped.
	writeExec(t, filepath.Join(realNVM, "v0.10.48", "bin", "node"), 0o755)
	writeExec(t, filepath.Join(realNVM, "versions", "io.js", "v3.3.1", "bin", "iojs"), 0o755)

	src := nvm.New(nvm.Options{
		NVMDir:  linkNVM,
		Workers: 2,
	})

	if owned := src.OwnedPaths(); len(owned) != 1 || owned[0] != realNVM {
		t.Fatalf("OwnedPaths() = %v, want [%s]", owned, realNVM)
	}

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error = %v", err)
	}

	byID := make(map[string]model.Entry, len(entries))
	var gotIDs []string
	for _, e := range entries {
		byID[e.ID] = e
		gotIDs = append(gotIDs, e.ID)
	}
	slices.Sort(gotIDs)

	wantIDs := []string{
		filepath.Join(v20Bin, "eslint"),
		filepath.Join(v20Bin, "node"),
		filepath.Join(v22Bin, "node"),
		filepath.Join(v22Bin, "npm"),
		filepath.Join(v22Bin, "tsc"),
	}
	slices.Sort(wantIDs)

	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("got IDs = %v, want %v", gotIDs, wantIDs)
	}

	tsc := byID[filepath.Join(v22Bin, "tsc")]
	if tsc.Source != "nvm" || tsc.Name != "tsc" || tsc.Path != tsc.ID {
		t.Errorf("unexpected tsc identity: %+v", tsc)
	}
	if tsc.Metadata["node_version"] != "v22.14.0" {
		t.Errorf("tsc node_version = %q, want %q", tsc.Metadata["node_version"], "v22.14.0")
	}
	if tsc.Mode&fs.ModeSymlink == 0 || tsc.SymlinkTarget != "../lib/node_modules/typescript/bin/tsc" {
		t.Errorf("tsc lstat/readlink = (mode=%v, target=%q), want symlink to ../lib/node_modules/typescript/bin/tsc", tsc.Mode, tsc.SymlinkTarget)
	}

	eslint := byID[filepath.Join(v20Bin, "eslint")]
	if eslint.Metadata["node_version"] != "v20.11.1" {
		t.Errorf("eslint node_version = %q, want %q", eslint.Metadata["node_version"], "v20.11.1")
	}
}

func TestDiscoverIgnoredDirsPermissionsEmptyAndCancel(t *testing.T) {
	t.Run("existing nvm root without versions/node returns empty nil error", func(t *testing.T) {
		nvmDir := t.TempDir()
		src := nvm.New(nvm.Options{NVMDir: nvmDir})
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() err = %v, want nil", err)
		}
		if len(entries) != 0 {
			t.Errorf("entries = %v, want empty", entries)
		}
	})

	t.Run("ignored version dirs skipped before opening and EACCES warns non-fatally", func(t *testing.T) {
		nvmDir := t.TempDir()
		ignVer := filepath.Join(nvmDir, "versions", "node", "v18.0.0")
		mixedVer := filepath.Join(nvmDir, "versions", "node", "v20.0.0")
		lockedVer := filepath.Join(nvmDir, "versions", "node", "v21.0.0")
		okVer := filepath.Join(nvmDir, "versions", "node", "v22.0.0")

		writeExec(t, filepath.Join(ignVer, "bin", "node"), 0o755)
		writeExec(t, filepath.Join(mixedVer, "bin", "node"), 0o755)
		writeExec(t, filepath.Join(mixedVer, "bin", "tsc"), 0o755)
		writeExec(t, filepath.Join(lockedVer, "bin", "node"), 0o755)
		writeExec(t, filepath.Join(okVer, "bin", "node"), 0o755)

		if os.Geteuid() != 0 {
			if err := os.Chmod(ignVer, 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(ignVer, 0o755) })

			if err := os.Chmod(filepath.Join(lockedVer, "bin"), 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(lockedVer, "bin"), 0o755) })
		}

		rules, err := filter.New(filter.Options{
			ConfigIgnoredPaths: []string{ignVer, mixedVer},
			ConfigExemptPaths:  []string{filepath.Join(mixedVer, "bin", "tsc")},
		})
		if err != nil {
			t.Fatal(err)
		}

		var mu sync.Mutex
		var warnings []string
		src := nvm.New(nvm.Options{
			NVMDir:     nvmDir,
			Workers:    3,
			IgnoreDir:  rules.ShouldSkipDir,
			IgnorePath: rules.IsIgnored,
			Warn: func(msg string) {
				mu.Lock()
				warnings = append(warnings, msg)
				mu.Unlock()
			},
		})

		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() err = %v, want nil", err)
		}

		var gotIDs []string
		for _, e := range entries {
			gotIDs = append(gotIDs, e.ID)
		}
		slices.Sort(gotIDs)
		wantIDs := []string{
			filepath.Join(mixedVer, "bin", "tsc"),
			filepath.Join(okVer, "bin", "node"),
		}
		slices.Sort(wantIDs)
		if !slices.Equal(gotIDs, wantIDs) {
			t.Errorf("got IDs = %v, want %v", gotIDs, wantIDs)
		}

		if os.Geteuid() != 0 {
			joined := strings.Join(warnings, "\n")
			if strings.Contains(joined, ignVer) {
				t.Errorf("warnings must not include ignored dir %q: %v", ignVer, warnings)
			}
			if !strings.Contains(joined, filepath.Join(lockedVer, "bin")) {
				t.Errorf("warnings = %v, want warning for unreadable %q", warnings, filepath.Join(lockedVer, "bin"))
			}
		}
	})

	t.Run("canceled context returns error", func(t *testing.T) {
		nvmDir := t.TempDir()
		writeExec(t, filepath.Join(nvmDir, "versions", "node", "v22.0.0", "bin", "node"), 0o755)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		src := nvm.New(nvm.Options{NVMDir: nvmDir, Workers: 2})
		if _, err := src.Discover(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Discover(canceled) err = %v, want context.Canceled", err)
		}
	})
}
