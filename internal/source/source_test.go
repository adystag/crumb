package source_test

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

func TestDefaultWorkers(t *testing.T) {
	tests := []struct {
		name       string
		gomaxprocs int
		softNofile uint64
		want       int
	}{
		{name: "typical cpu and nofile", gomaxprocs: 8, softNofile: 1024, want: 8},
		{name: "high cpu capped at 16", gomaxprocs: 64, softNofile: 4096, want: 16},
		{name: "zero gomaxprocs clamped to 1", gomaxprocs: 0, softNofile: 1024, want: 1},
		{name: "low softNofile caps workers", gomaxprocs: 16, softNofile: 32, want: 4},
		{name: "tiny softNofile floors at 1", gomaxprocs: 8, softNofile: 4, want: 1},
		{name: "zero softNofile floors at 1", gomaxprocs: 8, softNofile: 0, want: 1},
		{name: "huge softNofile does not overflow", gomaxprocs: 12, softNofile: ^uint64(0), want: 12},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := source.DefaultWorkers(tc.gomaxprocs, tc.softNofile)
			if got != tc.want {
				t.Errorf("DefaultWorkers(%d, %d) = %d, want %d", tc.gomaxprocs, tc.softNofile, got, tc.want)
			}
		})
	}
}

func TestClampWorkers(t *testing.T) {
	tests := []struct {
		name       string
		requested  int
		softNofile uint64
		want       int
		wantErr    bool
	}{
		{name: "zero rejected", requested: 0, softNofile: 1024, wantErr: true},
		{name: "negative rejected", requested: -3, softNofile: 1024, wantErr: true},
		{name: "within fd cap", requested: 32, softNofile: 1024, want: 32},
		{name: "exceeds fd cap clamped", requested: 500, softNofile: 256, want: 32},
		{name: "tiny fd cap floors at 1", requested: 4, softNofile: 4, want: 1},
		{name: "huge softNofile does not overflow", requested: 24, softNofile: ^uint64(0), want: 24},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := source.ClampWorkers(tc.requested, tc.softNofile)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ClampWorkers(%d, %d) error = nil, want non-nil", tc.requested, tc.softNofile)
				}
				return
			}
			if err != nil {
				t.Fatalf("ClampWorkers(%d, %d) unexpected error: %v", tc.requested, tc.softNofile, err)
			}
			if got != tc.want {
				t.Errorf("ClampWorkers(%d, %d) = %d, want %d", tc.requested, tc.softNofile, got, tc.want)
			}
		})
	}
}

func TestSoftNofilePositive(t *testing.T) {
	n, err := source.SoftNofile()
	if err != nil {
		t.Fatalf("SoftNofile() unexpected error: %v", err)
	}
	if n == 0 {
		t.Errorf("SoftNofile() = 0, want > 0")
	}
}

func TestEnricherLstatReadlinkAndCachedLookup(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "tool")
	if err := os.WriteFile(target, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatalf("write target: %v", err)
	}
	link := filepath.Join(dir, "tool-link")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink: %v", err)
	}

	var uidCalls, gidCalls atomic.Int32
	enricher := &source.Enricher{
		LookupUID: func(id string) (string, error) {
			uidCalls.Add(1)
			return "alice", nil
		},
		LookupGID: func(id string) (string, error) {
			gidCalls.Add(1)
			return "", errors.New("unknown group")
		},
	}

	e1 := model.Entry{Source: "path", ID: target, Name: "tool", Path: target}
	if err := enricher.Enrich(&e1); err != nil {
		t.Fatalf("Enrich(target) error: %v", err)
	}
	if !e1.Mode.IsRegular() || e1.Mode.Perm() != 0o755 {
		t.Errorf("e1.Mode = %v, want regular 0755", e1.Mode)
	}
	if e1.Size == nil || *e1.Size == 0 {
		t.Errorf("e1.Size = %v, want non-zero", e1.Size)
	}
	if e1.ModTime == nil || e1.ModTime.IsZero() {
		t.Errorf("e1.ModTime = %v, want non-zero", e1.ModTime)
	}
	if e1.Owner != "alice" {
		t.Errorf("e1.Owner = %q, want %q", e1.Owner, "alice")
	}
	if e1.Group == "" || e1.Group == "alice" {
		t.Errorf("e1.Group = %q, want numeric GID fallback", e1.Group)
	}
	if e1.SymlinkTarget != "" {
		t.Errorf("e1.SymlinkTarget = %q, want empty", e1.SymlinkTarget)
	}

	e2 := model.Entry{Source: "path", ID: link, Name: "tool-link", Path: link}
	if err := enricher.Enrich(&e2); err != nil {
		t.Fatalf("Enrich(link) error: %v", err)
	}
	if e2.Mode&fs.ModeSymlink == 0 {
		t.Errorf("e2.Mode = %v, want symlink mode", e2.Mode)
	}
	if e2.SymlinkTarget != target {
		t.Errorf("e2.SymlinkTarget = %q, want %q", e2.SymlinkTarget, target)
	}

	// Both files belong to the same test user/group, so lookups must be cached.
	if uidCalls.Load() != 1 {
		t.Errorf("uidCalls = %d, want 1 (cached)", uidCalls.Load())
	}
	if gidCalls.Load() != 1 {
		t.Errorf("gidCalls = %d, want 1 (cached)", gidCalls.Load())
	}
}

func TestScanDirsAndScanExecDir(t *testing.T) {
	root := t.TempDir()
	dirA := filepath.Join(root, "a")
	dirB := filepath.Join(root, "b")
	targetDir := filepath.Join(root, "targets")
	for _, d := range []string{dirA, dirB, targetDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeFile := func(p string, mode fs.FileMode) {
		t.Helper()
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), mode); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(filepath.Join(dirA, "node"), 0o755)
	writeFile(filepath.Join(dirA, "readme.txt"), 0o644)
	writeFile(filepath.Join(dirA, "ignored"), 0o755)
	if err := os.Mkdir(filepath.Join(dirA, "subdir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dirA, "missing"), filepath.Join(dirA, "dangling")); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(dirA, "pipe"), 0o755); err != nil {
		t.Fatal(err)
	}

	realTarget := filepath.Join(targetDir, "tsc.js")
	writeFile(realTarget, 0o755)
	if err := os.Symlink(realTarget, filepath.Join(dirB, "tsc")); err != nil {
		t.Fatal(err)
	}

	// Alias link to verify CanonicalizeExisting and HasSegmentPrefix.
	aliasA := filepath.Join(root, "aliasA")
	if err := os.Symlink(dirA, aliasA); err != nil {
		t.Fatal(err)
	}
	if got := source.CanonicalizeExisting(aliasA); got != dirA {
		t.Errorf("CanonicalizeExisting(%q) = %q, want %q", aliasA, got, dirA)
	}
	if !source.HasSegmentPrefix(filepath.Join(dirA, "node"), dirA) || source.HasSegmentPrefix(dirA+"2", dirA) {
		t.Errorf("HasSegmentPrefix segment boundary check failed")
	}

	enricher := &source.Enricher{}
	var mu sync.Mutex
	var warnings []string

	entries, err := source.ScanDirs(t.Context(), []string{dirA, dirB, filepath.Join(root, "nonexistent")}, 2, func(ctx context.Context, dir string) ([]model.Entry, error) {
		return source.ScanExecDir(ctx, dir, source.DirScanOptions{
			SourceName: "nvm",
			IgnorePath: func(p string) bool { return filepath.Base(p) == "ignored" },
			Enricher:   enricher,
			Warn: func(msg string) {
				mu.Lock()
				warnings = append(warnings, msg)
				mu.Unlock()
			},
			Metadata: func(name string) map[string]string {
				return map[string]string{"dir": filepath.Base(dir), "bin": name}
			},
		})
	})
	if err != nil {
		t.Fatalf("ScanDirs() error = %v", err)
	}
	if len(warnings) != 0 {
		t.Errorf("unexpected warnings: %v", warnings)
	}

	var gotIDs []string
	byID := make(map[string]model.Entry, len(entries))
	for _, e := range entries {
		gotIDs = append(gotIDs, e.ID)
		byID[e.ID] = e
	}
	slices.Sort(gotIDs)
	wantIDs := []string{filepath.Join(dirA, "node"), filepath.Join(dirB, "tsc")}
	slices.Sort(wantIDs)
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("got IDs = %v, want %v", gotIDs, wantIDs)
	}

	tsc := byID[filepath.Join(dirB, "tsc")]
	if tsc.Source != "nvm" || tsc.Metadata["dir"] != "b" || tsc.SymlinkTarget != realTarget {
		t.Errorf("unexpected tsc entry: %+v", tsc)
	}

	// Canceled context returns error.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := source.ScanDirs(ctx, []string{dirA}, 2, func(ctx context.Context, dir string) ([]model.Entry, error) {
		return nil, nil
	}); !errors.Is(err, context.Canceled) {
		t.Errorf("ScanDirs(canceled) error = %v, want context.Canceled", err)
	}

	// Unreadable directory emits warning and returns nil, nil.
	if os.Geteuid() != 0 {
		locked := filepath.Join(root, "locked")
		if err := os.MkdirAll(locked, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o755) })

		var lockedWarn []string
		got, err := source.ScanExecDir(t.Context(), locked, source.DirScanOptions{
			SourceName: "nvm",
			Warn:       func(msg string) { lockedWarn = append(lockedWarn, msg) },
		})
		if err != nil || len(got) != 0 {
			t.Errorf("ScanExecDir(locked) = (%v, %v), want (nil, nil)", got, err)
		}
		if len(lockedWarn) == 0 || !strings.Contains(lockedWarn[0], locked) {
			t.Errorf("warnings = %v, want warning containing %q", lockedWarn, locked)
		}
	}
}

func TestScanDirsCancelsSiblingsOnFirstError(t *testing.T) {
	wantErr := errors.New("boom")
	var calls atomic.Int32
	firstStarted := make(chan struct{})
	siblingCanceled := make(chan struct{})

	start := time.Now()
	_, err := source.ScanDirs(t.Context(), []string{"d1", "d2"}, 2, func(ctx context.Context, _ string) ([]model.Entry, error) {
		if calls.Add(1) == 1 {
			close(firstStarted)
			select {
			case <-ctx.Done():
				close(siblingCanceled)
				return nil, ctx.Err()
			case <-time.After(2 * time.Second):
				return nil, errors.New("sibling worker context not canceled")
			}
		}
		<-firstStarted
		return nil, wantErr
	})
	elapsed := time.Since(start)

	if !errors.Is(err, wantErr) {
		t.Fatalf("ScanDirs() error = %v, want %v", err, wantErr)
	}
	select {
	case <-siblingCanceled:
	default:
		t.Fatalf("sibling worker did not observe ctx.Done() (elapsed=%s)", elapsed)
	}
	if elapsed > time.Second {
		t.Errorf("ScanDirs() took %s, expected prompt sibling cancellation", elapsed)
	}
}
