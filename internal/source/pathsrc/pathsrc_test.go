package pathsrc_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"

	"github.com/adystag/crumb/internal/filter"
	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source/pathsrc"
)

func writeExec(t *testing.T, path string, mode fs.FileMode) {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"), mode); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func TestDiscoverPrepFilteringAliasingAndShadowing(t *testing.T) {
	root := t.TempDir()
	usrBin := filepath.Join(root, "usr", "bin")
	localBin := filepath.Join(root, "usr", "local", "bin")
	if err := os.MkdirAll(usrBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(localBin, 0o755); err != nil {
		t.Fatal(err)
	}

	// Alias directory: /bin -> /usr/bin (Linux merged-/usr style).
	binAlias := filepath.Join(root, "bin")
	if err := os.Symlink(usrBin, binAlias); err != nil {
		t.Fatal(err)
	}

	// Shadowing executable in both usr/bin and usr/local/bin, plus unique executable.
	writeExec(t, filepath.Join(usrBin, "python3"), 0o755)
	writeExec(t, filepath.Join(localBin, "python3"), 0o755)
	writeExec(t, filepath.Join(usrBin, "ls"), 0o755)

	// Relative directory with an executable that MUST be skipped.
	relDir := filepath.Join(root, "rel")
	if err := os.MkdirAll(relDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExec(t, filepath.Join(relDir, "should-skip"), 0o755)
	t.Chdir(root)

	// Regular file listed in PATH should also be skipped.
	notADir := filepath.Join(root, "not-a-dir")
	writeExec(t, notADir, 0o755)

	pathEnv := strings.Join([]string{
		"",
		".",
		"./rel",
		filepath.Join(root, "does-not-exist"),
		notADir,
		binAlias,
		localBin,
		usrBin,
		"",
	}, ":")

	src := pathsrc.New(pathsrc.Options{
		PathEnv: pathEnv,
		Workers: 4,
	})

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error: %v", err)
	}

	var gotIDs []string
	for _, e := range entries {
		if e.Source != "path" {
			t.Errorf("entry %q Source = %q, want %q", e.ID, e.Source, "path")
		}
		gotIDs = append(gotIDs, e.ID)
	}
	slices.Sort(gotIDs)

	wantIDs := []string{
		filepath.Join(usrBin, "ls"),
		filepath.Join(usrBin, "python3"),
		filepath.Join(localBin, "python3"),
	}
	slices.Sort(wantIDs)

	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("discovered IDs = %v, want %v", gotIDs, wantIDs)
	}
}

func TestDiscoverExecutableQualification(t *testing.T) {
	dir := t.TempDir()
	targetDir := t.TempDir()

	execFile := filepath.Join(dir, "runme")
	writeExec(t, execFile, 0o750)

	targetExec := filepath.Join(targetDir, "realbin")
	writeExec(t, targetExec, 0o755)
	symExec := filepath.Join(dir, "symbin")
	if err := os.Symlink(targetExec, symExec); err != nil {
		t.Fatal(err)
	}

	// Non-qualifying entries:
	writeExec(t, filepath.Join(dir, "readme.txt"), 0o644) // non-executable
	if err := os.Mkdir(filepath.Join(dir, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "missing-target"), filepath.Join(dir, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetDir, filepath.Join(dir, "dir-link")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o755); err != nil {
		t.Fatal(err)
	}

	src := pathsrc.New(pathsrc.Options{
		PathEnv: dir,
		Workers: 2,
	})

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error: %v", err)
	}

	byName := make(map[string]model.Entry, len(entries))
	for _, e := range entries {
		byName[e.Name] = e
	}

	if len(byName) != 2 {
		t.Fatalf("got %d entries (%v), want 2", len(byName), byName)
	}
	if _, ok := byName["runme"]; !ok {
		t.Errorf("missing regular executable 'runme'")
	}
	sym, ok := byName["symbin"]
	if !ok {
		t.Fatalf("missing symlink executable 'symbin'")
	}
	if sym.SymlinkTarget != targetExec {
		t.Errorf("symbin SymlinkTarget = %q, want %q", sym.SymlinkTarget, targetExec)
	}
	if sym.Mode&fs.ModeSymlink == 0 {
		t.Errorf("symbin Mode = %v, want symlink mode", sym.Mode)
	}
}

func TestDiscoverSkipsOwnedPathsOnSegmentBoundary(t *testing.T) {
	root := t.TempDir()
	nvmDir := filepath.Join(root, ".nvm")
	nvmBin := filepath.Join(nvmDir, "versions", "node", "v22.0.0", "bin")
	nvmSibling := filepath.Join(root, ".nvm2", "bin")
	for _, d := range []string{nvmBin, nvmSibling} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec(t, filepath.Join(nvmBin, "node"), 0o755)
	writeExec(t, filepath.Join(nvmSibling, "tool"), 0o755)

	src := pathsrc.New(pathsrc.Options{
		PathEnv:    nvmBin + ":" + nvmSibling,
		Workers:    2,
		OwnedPaths: []string{nvmDir},
	})

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "tool" {
		t.Fatalf("got entries %+v, want only sibling 'tool'", entries)
	}
}

func TestDiscoverWarnsOnEACCESAndContinues(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory 0000 permissions")
	}

	root := t.TempDir()
	okDir := filepath.Join(root, "ok")
	lockedDir := filepath.Join(root, "locked")
	for _, d := range []string{okDir, lockedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec(t, filepath.Join(okDir, "good"), 0o755)
	writeExec(t, filepath.Join(lockedDir, "secret"), 0o755)

	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedDir, 0o755) })

	var mu sync.Mutex
	var warnings []string
	src := pathsrc.New(pathsrc.Options{
		PathEnv: lockedDir + ":" + okDir,
		Workers: 2,
		Warn: func(msg string) {
			mu.Lock()
			warnings = append(warnings, msg)
			mu.Unlock()
		},
	})

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error: %v, want non-fatal nil", err)
	}
	if len(entries) != 1 || entries[0].Name != "good" {
		t.Errorf("got entries %+v, want only 'good'", entries)
	}
	if len(warnings) == 0 || !strings.Contains(warnings[0], lockedDir) {
		t.Errorf("warnings = %v, want warning naming %q", warnings, lockedDir)
	}
}

func TestDiscoverConcurrentManyDirsAndCancellation(t *testing.T) {
	root := t.TempDir()
	var dirs []string
	for i := range 20 {
		d := filepath.Join(root, "bin"+string(rune('a'+i)))
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		writeExec(t, filepath.Join(d, "cmd"), 0o755)
		dirs = append(dirs, d)
	}

	src := pathsrc.New(pathsrc.Options{
		PathEnv: strings.Join(dirs, ":"),
		Workers: 4,
	})

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error: %v", err)
	}
	if len(entries) != 20 {
		t.Errorf("len(entries) = %d, want 20", len(entries))
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = src.Discover(ctx)
	if err == nil {
		t.Errorf("Discover(canceled) error = nil, want context.Canceled")
	}
}

func TestDiscoverSkipsIgnoredDirsAndFilesDuringScan(t *testing.T) {
	root := t.TempDir()
	ignoredDir := filepath.Join(root, "ignored")
	mixedDir := filepath.Join(root, "mixed")
	for _, d := range []string{ignoredDir, mixedDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExec(t, filepath.Join(ignoredDir, "hidden"), 0o755)
	writeExec(t, filepath.Join(mixedDir, "skipme"), 0o755)
	writeExec(t, filepath.Join(mixedDir, "keepme"), 0o755)

	if os.Geteuid() != 0 {
		// Make ignoredDir unreadable; because it is ignored, pathsrc must not even open it or warn.
		if err := os.Chmod(ignoredDir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(ignoredDir, 0o755) })
	}

	rules, err := filter.New(filter.Options{
		ConfigIgnoredPaths: []string{ignoredDir, mixedDir},
		ConfigExemptPaths:  []string{filepath.Join(mixedDir, "keepme")},
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	var warnings []string
	src := pathsrc.New(pathsrc.Options{
		PathEnv:    ignoredDir + ":" + mixedDir,
		Workers:    2,
		IgnoreDir:  rules.ShouldSkipDir,
		IgnorePath: rules.IsIgnored,
		Warn: func(msg string) {
			warnings = append(warnings, msg)
		},
	})

	entries, err := src.Discover(t.Context())
	if err != nil {
		t.Fatalf("Discover() error: %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("warnings = %v, want none for skipped ignored dir", warnings)
	}
	if len(entries) != 1 || entries[0].Name != "keepme" {
		t.Fatalf("entries = %+v, want only keepme", entries)
	}
}
