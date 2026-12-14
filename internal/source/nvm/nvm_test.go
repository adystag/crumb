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
		if root, ok := src.RootDir(); ok || root != "" {
			t.Errorf("RootDir() = (%q, %v), want (\"\", false) when unavailable", root, ok)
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
		if root, ok := src.RootDir(); ok || root != "" {
			t.Errorf("RootDir() = (%q, %v), want (\"\", false)", root, ok)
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
		if got, ok := s1.RootDir(); !ok || got != explicit {
			t.Errorf("step 1 RootDir() = (%q, %v), want (%q, true)", got, ok, explicit)
		}

		// 2. XDG_CONFIG_HOME/nvm wins over ~/.config/nvm and ~/.nvm.
		s2 := nvm.New(nvm.Options{
			XDGConfigHome: xdg,
			HomeDir:       home,
		})
		if got, ok := s2.RootDir(); !ok || got != xdgDir {
			t.Errorf("step 2 RootDir() = (%q, %v), want (%q, true)", got, ok, xdgDir)
		}

		// 3. ~/.config/nvm wins when XDG_CONFIG_HOME is empty or lacks nvm/.
		s3 := nvm.New(nvm.Options{
			XDGConfigHome: t.TempDir(),
			HomeDir:       home,
		})
		if got, ok := s3.RootDir(); !ok || got != dotConfigDir {
			t.Errorf("step 3 RootDir() = (%q, %v), want (%q, true)", got, ok, dotConfigDir)
		}

		// 4. ~/.nvm used when ~/.config/nvm does not exist.
		if err := os.RemoveAll(dotConfigDir); err != nil {
			t.Fatal(err)
		}
		s4 := nvm.New(nvm.Options{
			HomeDir: home,
		})
		if got, ok := s4.RootDir(); !ok || got != legacyDir {
			t.Errorf("step 4 RootDir() = (%q, %v), want (%q, true)", got, ok, legacyDir)
		}
	})

	t.Run("relative NVM_DIR resolves to absolute canonical root and ExemptPaths", func(t *testing.T) {
		root := t.TempDir()
		relNVM := filepath.Join(root, "rel-nvm")
		v22Dir := filepath.Join(relNVM, "versions", "node", "v22.14.0")
		writeExec(t, filepath.Join(v22Dir, "bin", "node"), 0o755)
		t.Chdir(root)

		src := nvm.New(nvm.Options{NVMDir: "./rel-nvm"})
		gotRoot, ok := src.RootDir()
		if !ok || !filepath.IsAbs(gotRoot) || gotRoot != relNVM {
			t.Fatalf("RootDir() = (%q, %v), want absolute (%q, true)", gotRoot, ok, relNVM)
		}
		if gotExempt := src.ExemptPaths(); !slices.Equal(gotExempt, []string{relNVM}) {
			t.Errorf("ExemptPaths() = %v, want [%s]", gotExempt, relNVM)
		}

		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		if len(entries) != 1 || entries[0].ID != v22Dir || entries[0].Path != v22Dir {
			t.Errorf("Discover() = %+v, want single entry with ID/Path %q", entries, v22Dir)
		}
	})

	t.Run("symlinked versions/node preserves canonical nvm path and adds target to ExemptPaths", func(t *testing.T) {
		root := t.TempDir()
		nvmDir := filepath.Join(root, ".nvm")
		externalNodes := filepath.Join(root, "external-nodes")
		writeExec(t, filepath.Join(externalNodes, "v22.14.0", "bin", "node"), 0o755)
		if err := os.MkdirAll(filepath.Join(nvmDir, "versions"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(externalNodes, filepath.Join(nvmDir, "versions", "node")); err != nil {
			t.Fatal(err)
		}

		src := nvm.New(nvm.Options{NVMDir: nvmDir})
		wantExempt := []string{nvmDir, externalNodes}
		if got := src.ExemptPaths(); !slices.Equal(got, wantExempt) {
			t.Errorf("ExemptPaths() = %v, want %v", got, wantExempt)
		}

		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error = %v", err)
		}
		wantPath := filepath.Join(nvmDir, "versions", "node", "v22.14.0")
		if len(entries) != 1 || entries[0].ID != wantPath || entries[0].Path != wantPath {
			t.Errorf("Discover() = %+v, want single entry with ID/Path %q", entries, wantPath)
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

func TestDiscoverNodeVersionsAndSkipLegacyAndInvalid(t *testing.T) {
	root := t.TempDir()
	realNVM := filepath.Join(root, "real-nvm")
	linkNVM := filepath.Join(root, "nvm-link")
	if err := os.MkdirAll(realNVM, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realNVM, linkNVM); err != nil {
		t.Fatal(err)
	}

	versionsDir := filepath.Join(realNVM, "versions", "node")

	// Modern Node v22.14.0 (bundled node + npm + global tsc; only 1 version Entry must be emitted).
	v22Dir := filepath.Join(versionsDir, "v22.14.0")
	v22Bin := filepath.Join(v22Dir, "bin")
	writeExec(t, filepath.Join(v22Bin, "node"), 0o755)
	writeExec(t, filepath.Join(v22Bin, "npm"), 0o755)
	writeExec(t, filepath.Join(v22Bin, "tsc"), 0o755)

	// Inactive Node v20.11.1 where bin/node is a symlink to an executable regular file.
	v20Dir := filepath.Join(versionsDir, "v20.11.1")
	v20RealNode := filepath.Join(v20Dir, "libexec", "node-real")
	writeExec(t, v20RealNode, 0o755)
	if err := os.MkdirAll(filepath.Join(v20Dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../libexec/node-real", filepath.Join(v20Dir, "bin", "node")); err != nil {
		t.Fatal(err)
	}

	// Non-qualifying directories under versions/node:
	// 1. Missing bin/node (empty bin/).
	if err := os.MkdirAll(filepath.Join(versionsDir, "v18.0.0", "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	// 2. Non-executable bin/node.
	writeExec(t, filepath.Join(versionsDir, "v19.0.0", "bin", "node"), 0o644)
	// 3. Regular file directly under versions/node.
	writeExec(t, filepath.Join(versionsDir, "README"), 0o644)
	// 4. Dangling symlink under versions/node.
	if err := os.Symlink(filepath.Join(versionsDir, "missing"), filepath.Join(versionsDir, "broken")); err != nil {
		t.Fatal(err)
	}

	// Optional $NVM_DIR/current symlink must not cause duplicate entries.
	if err := os.Symlink(v22Dir, filepath.Join(realNVM, "current")); err != nil {
		t.Fatal(err)
	}

	// Legacy Node < v0.12.0 and io.js layouts MUST be skipped.
	writeExec(t, filepath.Join(realNVM, "v0.10.48", "bin", "node"), 0o755)
	writeExec(t, filepath.Join(realNVM, "versions", "io.js", "v3.3.1", "bin", "iojs"), 0o755)

	src := nvm.New(nvm.Options{NVMDir: linkNVM})

	if gotRoot, ok := src.RootDir(); !ok || gotRoot != realNVM {
		t.Fatalf("RootDir() = (%q, %v), want (%q, true)", gotRoot, ok, realNVM)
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

	wantIDs := []string{v20Dir, v22Dir}
	slices.Sort(wantIDs)

	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("got IDs = %v, want %v", gotIDs, wantIDs)
	}

	v22 := byID[v22Dir]
	if v22.Source != "nvm" || v22.Name != "v22.14.0" || v22.Path != v22Dir || v22.ID != v22Dir {
		t.Errorf("unexpected v22 identity: %+v", v22)
	}
	if v22.Metadata["node_version"] != "v22.14.0" {
		t.Errorf("v22 node_version = %q, want %q", v22.Metadata["node_version"], "v22.14.0")
	}
	if !v22.Mode.IsDir() || v22.Size == nil || v22.ModTime == nil || v22.Owner == "" || v22.Group == "" {
		t.Errorf("v22 missing lstat directory enrichment: %+v", v22)
	}

	v20 := byID[v20Dir]
	if v20.Name != "v20.11.1" || v20.Metadata["node_version"] != "v20.11.1" {
		t.Errorf("unexpected v20 entry: %+v", v20)
	}
}

func TestDiscoverDeduplicatesSymlinkAliasesPreferringRealDirs(t *testing.T) {
	root := t.TempDir()
	nvmDir := filepath.Join(root, "nvm")
	versionsDir := filepath.Join(nvmDir, "versions", "node")

	// Real dir v22.14.0 AND symlink "lts" (alphabetically earlier!) pointing to v22.14.0.
	v22Dir := filepath.Join(versionsDir, "v22.14.0")
	writeExec(t, filepath.Join(v22Dir, "bin", "node"), 0o755)
	if err := os.Symlink(v22Dir, filepath.Join(versionsDir, "lts")); err != nil {
		t.Fatal(err)
	}

	// External Node install referenced ONLY via two symlinks ("alias-a" and "alias-b"):
	// first symlink alphabetically ("alias-a") should be kept.
	extDir := filepath.Join(root, "opt-node")
	writeExec(t, filepath.Join(extDir, "bin", "node"), 0o755)
	aliasA := filepath.Join(versionsDir, "alias-a")
	aliasB := filepath.Join(versionsDir, "alias-b")
	if err := os.Symlink(extDir, aliasA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(extDir, aliasB); err != nil {
		t.Fatal(err)
	}

	src := nvm.New(nvm.Options{NVMDir: nvmDir})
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

	wantIDs := []string{aliasA, v22Dir}
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("got IDs = %v, want %v", gotIDs, wantIDs)
	}

	if got := byID[v22Dir]; got.Name != "v22.14.0" || !got.Mode.IsDir() {
		t.Errorf("real dir entry = %+v, want real dir v22.14.0", got)
	}
	if got := byID[aliasA]; got.Name != "alias-a" || got.Mode&fs.ModeSymlink == 0 || got.SymlinkTarget != extDir {
		t.Errorf("symlink fallback entry = %+v, want symlink alias-a -> %s", got, extDir)
	}
}

func TestDiscoverPermissionsEmptyAndCancel(t *testing.T) {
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

	t.Run("EACCES on version bin warns non-fatally and continues", func(t *testing.T) {
		nvmDir := t.TempDir()
		lockedVer := filepath.Join(nvmDir, "versions", "node", "v21.0.0")
		okVer := filepath.Join(nvmDir, "versions", "node", "v22.0.0")

		writeExec(t, filepath.Join(lockedVer, "bin", "node"), 0o755)
		writeExec(t, filepath.Join(okVer, "bin", "node"), 0o755)

		if os.Geteuid() != 0 {
			if err := os.Chmod(filepath.Join(lockedVer, "bin"), 0o000); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = os.Chmod(filepath.Join(lockedVer, "bin"), 0o755) })
		}

		var mu sync.Mutex
		var warnings []string
		src := nvm.New(nvm.Options{
			NVMDir: nvmDir,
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

		if os.Geteuid() != 0 {
			wantIDs := []string{okVer}
			if !slices.Equal(gotIDs, wantIDs) {
				t.Errorf("got IDs = %v, want %v", gotIDs, wantIDs)
			}
			joined := strings.Join(warnings, "\n")
			if !strings.Contains(joined, filepath.Join(lockedVer, "bin", "node")) {
				t.Errorf("warnings = %v, want warning for unreadable %q", warnings, filepath.Join(lockedVer, "bin", "node"))
			}
		}
	})

	t.Run("canceled context returns error", func(t *testing.T) {
		nvmDir := t.TempDir()
		writeExec(t, filepath.Join(nvmDir, "versions", "node", "v22.0.0", "bin", "node"), 0o755)

		ctx, cancel := context.WithCancel(t.Context())
		cancel()

		src := nvm.New(nvm.Options{NVMDir: nvmDir})
		if _, err := src.Discover(ctx); !errors.Is(err, context.Canceled) {
			t.Errorf("Discover(canceled) err = %v, want context.Canceled", err)
		}
	})
}
