package cli_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/baseline"
	"github.com/adystag/crumb/internal/cli"
	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

func isolateHostEnv(t *testing.T) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())
	t.Setenv("NVM_DIR", "")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("CRUMB_CONFIG", "")
	t.Setenv("CRUMB_BASELINE", "")
}

func TestRunAuditNoBaselineListsPathEntriesAndNotice(t *testing.T) {
	isolateHostEnv(t)
	dirA := t.TempDir()
	dirB := t.TempDir()
	for _, p := range []string{
		filepath.Join(dirA, "ztool"),
		filepath.Join(dirB, "atool"),
	} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), nil, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    dirA + ":" + dirB,
		SoftNofile: 1024,
		GOMAXPROCS: 4,
	})

	if code != 0 {
		t.Fatalf("Run() exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}

	wantNotice := "crumb: no baseline found; listing all discovered entries (run 'crumb init' to create one)\n"
	if stderr.String() != wantNotice {
		t.Errorf("stderr = %q, want %q", stderr.String(), wantNotice)
	}

	lines := strings.Split(strings.TrimSuffix(stdout.String(), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("got %d stdout lines, want 2:\n%s", len(lines), stdout.String())
	}
	if !strings.Contains(lines[0], "[path]") || !strings.Contains(lines[1], "[path]") {
		t.Errorf("expected [path] source tag in lines: %v", lines)
	}
	// Canonical (source, id) order sorts dirA/ztool vs dirB/atool by full path.
	p1 := filepath.Join(dirA, "ztool")
	p2 := filepath.Join(dirB, "atool")
	if p1 < p2 {
		if !strings.HasSuffix(lines[0], p1) || !strings.HasSuffix(lines[1], p2) {
			t.Errorf("unexpected sort order: %v", lines)
		}
	} else {
		if !strings.HasSuffix(lines[0], p2) || !strings.HasSuffix(lines[1], p1) {
			t.Errorf("unexpected sort order: %v", lines)
		}
	}
}

func TestRunConcurrencyValidationAndVerbose(t *testing.T) {
	isolateHostEnv(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	for _, args := range [][]string{
		{"--concurrency", "0"},
		{"-j", "0"},
		{"-j", "-1"},
		{"--concurrency", "notanint"},
	} {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), args, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    dir,
			SoftNofile: 1024,
			GOMAXPROCS: 4,
		})
		if code != 1 {
			t.Errorf("args %v: exit = %d, want 1", args, code)
		}
		if stdout.Len() != 0 {
			t.Errorf("args %v: expected empty stdout, got %q", args, stdout.String())
		}
		if stderr.Len() == 0 {
			t.Errorf("args %v: expected error on stderr", args)
		}
	}

	// Valid override clamped to softNofile/8 (64/8 = 8) with -v diagnostics.
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"-j", "99", "-v"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    dir,
		SoftNofile: 64,
		GOMAXPROCS: 4,
	})
	if code != 0 {
		t.Fatalf("Run(-j 99 -v) exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stderr.String(), "workers=8") {
		t.Errorf("verbose stderr = %q, want clamped workers=8", stderr.String())
	}
}

func TestRunVersionAndHelpAndUnknownArgs(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr bool
	}{
		{name: "version subcommand", args: []string{"version"}, wantCode: 0, wantStdout: "crumb " + cli.Version},
		{name: "version flag", args: []string{"--version"}, wantCode: 0, wantStdout: "crumb " + cli.Version},
		{name: "help long", args: []string{"--help"}, wantCode: 0, wantStdout: "Usage:"},
		{name: "help short", args: []string{"-h"}, wantCode: 0, wantStdout: "Usage:"},
		{name: "unknown flag", args: []string{"--nope"}, wantCode: 1, wantStderr: true},
		{name: "unknown subcommand", args: []string{"list"}, wantCode: 1, wantStderr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := cli.Run(t.Context(), tc.args, cli.Options{
				Stdout:     &stdout,
				Stderr:     &stderr,
				PathEnv:    t.TempDir(),
				SoftNofile: 1024,
				GOMAXPROCS: 2,
			})
			if code != tc.wantCode {
				t.Errorf("exit = %d, want %d (stderr=%q)", code, tc.wantCode, stderr.String())
			}
			if tc.wantStdout != "" && !strings.Contains(stdout.String(), tc.wantStdout) {
				t.Errorf("stdout = %q, want substring %q", stdout.String(), tc.wantStdout)
			}
			if tc.wantStderr && stderr.Len() == 0 {
				t.Errorf("expected error on stderr, got empty")
			}
		})
	}

	t.Run("help organizes command-specific flags separately from Global Flags", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--help"}, cli.Options{
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 0 {
			t.Fatalf("--help exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		help := stdout.String()
		for _, section := range []string{"Audit Flags:", "Init Flags:", "Status Flags:", "Sources Flags:", "Global Flags:"} {
			if !strings.Contains(help, section) {
				t.Fatalf("help missing section %q:\n%s", section, help)
			}
		}

		_, afterAudit, _ := strings.Cut(help, "Audit Flags:")
		auditSection, _, _ := strings.Cut(afterAudit, "Init Flags:")
		if !strings.Contains(auditSection, "--json") || !strings.Contains(auditSection, "--plain") {
			t.Errorf("Audit Flags missing --json/--plain:\n%s", auditSection)
		}

		_, afterStatus, _ := strings.Cut(help, "Status Flags:")
		statusSection, _, _ := strings.Cut(afterStatus, "Sources Flags:")
		if !strings.Contains(statusSection, "--json") {
			t.Errorf("Status Flags missing --json:\n%s", statusSection)
		}

		_, afterSources, _ := strings.Cut(help, "Sources Flags:")
		sourcesSection, globalSection, _ := strings.Cut(afterSources, "Global Flags:")
		if !strings.Contains(sourcesSection, "--json") {
			t.Errorf("Sources Flags missing --json:\n%s", sourcesSection)
		}
		if strings.Contains(globalSection, "--json") || strings.Contains(globalSection, "--plain") {
			t.Errorf("Global Flags must not list --json or --plain:\n%s", globalSection)
		}
	})

	t.Run("version write failure returns exit 1 and reports error", func(t *testing.T) {
		for _, args := range [][]string{{"--version"}, {"version"}} {
			var stderr bytes.Buffer
			code := cli.Run(t.Context(), args, cli.Options{
				Stdout: errWriter{},
				Stderr: &stderr,
			})
			if code != 1 {
				t.Errorf("%v with failing stdout: exit = %d, want 1", args, code)
			}
			if stderr.Len() == 0 {
				t.Errorf("%v with failing stdout: expected error on stderr", args)
			}
		}
	})
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) {
	return 0, errors.New("write failed")
}

func TestRunEACCESEmitsWarningAndExitsZero(t *testing.T) {
	isolateHostEnv(t)
	if os.Geteuid() == 0 {
		t.Skip("root bypasses directory 0000 permissions")
	}

	root := t.TempDir()
	okDir := filepath.Join(root, "ok")
	badDir := filepath.Join(root, "bad")
	if err := os.MkdirAll(okDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(badDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(okDir, "okbin"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(badDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(badDir, 0o755) })

	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), nil, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    badDir + ":" + okDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "okbin") {
		t.Errorf("stdout = %q, want okbin", stdout.String())
	}
	if !strings.Contains(stderr.String(), badDir) {
		t.Errorf("stderr = %q, want warning naming %q", stderr.String(), badDir)
	}
}

func TestRunSignalExitCodes(t *testing.T) {
	tests := []struct {
		name     string
		sig      os.Signal
		wantCode int
	}{
		{name: "SIGINT", sig: syscall.SIGINT, wantCode: 130},
		{name: "SIGTERM", sig: syscall.SIGTERM, wantCode: 143},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancelCause(t.Context())
			cancel(cli.NewSignalError(tc.sig))

			var stdout, stderr bytes.Buffer
			code := cli.Run(ctx, nil, cli.Options{
				Stdout:     &stdout,
				Stderr:     &stderr,
				PathEnv:    t.TempDir(),
				SoftNofile: 1024,
				GOMAXPROCS: 2,
			})
			if code != tc.wantCode {
				t.Errorf("exit = %d, want %d", code, tc.wantCode)
			}
		})
	}
}

type stubSource struct {
	name    string
	entries []model.Entry
	err     error
}

func (s stubSource) Name() string { return s.name }
func (s stubSource) Discover(ctx context.Context) ([]model.Entry, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return s.entries, s.err
}

func TestRunInitDiffAndAllFlag(t *testing.T) {
	isolateHostEnv(t)
	binDir := t.TempDir()
	baseTool := filepath.Join(binDir, "basebin")
	if err := os.WriteFile(baseTool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	baselinePath := filepath.Join(t.TempDir(), "state", "baseline.json")
	fixedNow := func() time.Time {
		return time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	}

	// 1. crumb init creates baseline.
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"init", "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    binDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
		Now:        fixedNow,
	})
	if code != 0 {
		t.Fatalf("crumb init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("crumb init unexpected stderr: %q", stderr.String())
	}

	// 2. Audit immediately after init lists nothing.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    binDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit after init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout when no new entries, got %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Errorf("expected empty stderr when baseline exists, got %q", stderr.String())
	}

	// 3. Install a new binary; audit lists only the new binary.
	newTool := filepath.Join(binDir, "newbin")
	if err := os.WriteFile(newTool, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    binDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit with newbin exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), newTool) || strings.Contains(stdout.String(), baseTool) {
		t.Errorf("audit stdout = %q, want only %q", stdout.String(), newTool)
	}

	// 4. --all / -a bypasses Baseline suppression.
	for _, flagName := range []string{"--all", "-a"} {
		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"--baseline", baselinePath, flagName}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("audit %s exit = %d, want 0", flagName, code)
		}
		if !strings.Contains(stdout.String(), baseTool) || !strings.Contains(stdout.String(), newTool) {
			t.Errorf("audit %s stdout = %q, want both %q and %q", flagName, stdout.String(), baseTool, newTool)
		}
	}
}

func TestRunInitRefusalForceAndSourceFailure(t *testing.T) {
	isolateHostEnv(t)
	t.Run("re-init refuses with created_at and leaves file intact", func(t *testing.T) {
		dir := t.TempDir()
		baselinePath := filepath.Join(dir, "baseline.json")
		created := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
		orig := baseline.New(created, "0.1.0", []string{"path"}, nil)
		if err := baseline.Save(t.Context(), baselinePath, orig); err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 {
			t.Fatalf("re-init exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "2026-12-11T03:00:00Z") {
			t.Errorf("re-init stderr = %q, want created_at timestamp", stderr.String())
		}
		afterBytes, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterBytes) != string(origBytes) {
			t.Errorf("baseline file was modified during refused re-init")
		}
	})

	t.Run("re-init refuses on corrupt baseline without modifying it", func(t *testing.T) {
		dir := t.TempDir()
		baselinePath := filepath.Join(dir, "baseline.json")
		corrupt := []byte("{corrupt")
		if err := os.WriteFile(baselinePath, corrupt, 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 {
			t.Fatalf("re-init on corrupt exit = %d, want 1", code)
		}
		if stderr.Len() == 0 {
			t.Errorf("expected warning on stderr")
		}
		after, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(after) != string(corrupt) {
			t.Errorf("corrupt file modified on refused re-init")
		}
	})

	t.Run("init --force overwrites cleanly with no .bak file", func(t *testing.T) {
		dir := t.TempDir()
		baselinePath := filepath.Join(dir, "baseline.json")
		if err := os.WriteFile(baselinePath, []byte("{corrupt"), 0o600); err != nil {
			t.Fatal(err)
		}

		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(binDir, "tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "-f", "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("init -f exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}

		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "baseline.json" {
			t.Errorf("unexpected files in baseline dir after -f: %v", entries)
		}

		loaded, err := baseline.Load(baselinePath)
		if err != nil {
			t.Fatalf("Load() after init -f error: %v", err)
		}
		if len(loaded.Entries) != 1 || loaded.Entries[0].Name != "tool" {
			t.Errorf("loaded.Entries = %+v, want [tool]", loaded.Entries)
		}
	})

	t.Run("init aborts all-or-nothing on source error without overwriting", func(t *testing.T) {
		dir := t.TempDir()
		baselinePath := filepath.Join(dir, "baseline.json")
		orig := baseline.New(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), "0.1.0", []string{"path"}, nil)
		if err := baseline.Save(t.Context(), baselinePath, orig); err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "--force", "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
			Sources: []source.Source{
				stubSource{name: "path", entries: []model.Entry{{Source: "path", ID: "/bin/ls", Name: "ls"}}},
				stubSource{name: "plugin", err: errors.New("plugin crashed")},
			},
		})
		if code != 1 {
			t.Fatalf("init on source failure exit = %d, want 1", code)
		}
		if !strings.Contains(stderr.String(), "plugin crashed") {
			t.Errorf("stderr = %q, want source error", stderr.String())
		}
		afterBytes, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterBytes) != string(origBytes) {
			t.Errorf("existing baseline was overwritten despite source failure")
		}
	})
}

func TestRunStatusAndCorruptBaselineHardFail(t *testing.T) {
	isolateHostEnv(t)
	t.Run("status with missing baseline prints clean message and exits 0", func(t *testing.T) {
		baselinePath := filepath.Join(t.TempDir(), "missing.json")
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"status", "--baseline", baselinePath}, cli.Options{
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 0 {
			t.Fatalf("status (missing) exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stdout.String(), baselinePath) {
			t.Errorf("status stdout = %q, want baseline path %q", stdout.String(), baselinePath)
		}
		if stderr.Len() != 0 {
			t.Errorf("status (missing) unexpected stderr: %q", stderr.String())
		}
	})

	t.Run("status displays baseline metadata and per-source counts", func(t *testing.T) {
		baselinePath := filepath.Join(t.TempDir(), "baseline.json")
		b := baseline.New(
			time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC),
			"0.1.0",
			[]string{"path", "nvm"},
			[]model.Entry{
				{Source: "path", ID: "/usr/bin/a", Name: "a", Path: "/usr/bin/a"},
				{Source: "path", ID: "/usr/bin/b", Name: "b", Path: "/usr/bin/b"},
			},
		)
		if err := baseline.Save(t.Context(), baselinePath, b); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--baseline", baselinePath, "status"}, cli.Options{
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 0 {
			t.Fatalf("status exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{
			baselinePath,
			"2026-12-11T03:00:00Z",
			"0.1.0",
			"nvm",
			"path",
			"2",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("status stdout missing %q:\n%s", want, out)
			}
		}
	})

	t.Run("status --json emits clean JSON for missing and existing baselines", func(t *testing.T) {
		missingPath := filepath.Join(t.TempDir(), "missing.json")
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"status", "--baseline", missingPath, "--json"}, cli.Options{
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 0 {
			t.Fatalf("status --json (missing) exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("status --json (missing) unexpected stderr: %q", stderr.String())
		}
		var missingObj map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &missingObj); err != nil {
			t.Fatalf("status --json (missing) invalid JSON: %v\n%s", err, stdout.String())
		}
		if missingObj["path"] != missingPath {
			t.Errorf("path = %v, want %q", missingObj["path"], missingPath)
		}
		if missingObj["exists"] != false {
			t.Errorf("exists = %v, want false", missingObj["exists"])
		}
		if missingObj["total_entries"] != float64(0) {
			t.Errorf("total_entries = %v, want 0", missingObj["total_entries"])
		}
		if _, hasCreatedAt := missingObj["created_at"]; hasCreatedAt {
			t.Errorf("missing baseline JSON unexpectedly contains created_at: %v", missingObj["created_at"])
		}

		existingPath := filepath.Join(t.TempDir(), "baseline.json")
		b := baseline.New(
			time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC),
			"0.1.0",
			[]string{"path", "nvm"},
			[]model.Entry{
				{Source: "path", ID: "/usr/bin/a", Name: "a", Path: "/usr/bin/a"},
				{Source: "path", ID: "/usr/bin/b", Name: "b", Path: "/usr/bin/b"},
			},
		)
		if err := baseline.Save(t.Context(), existingPath, b); err != nil {
			t.Fatal(err)
		}

		for _, args := range [][]string{
			{"status", "--baseline", existingPath, "--json"},
			{"--baseline", existingPath, "--json", "status"},
		} {
			stdout.Reset()
			stderr.Reset()
			code = cli.Run(t.Context(), args, cli.Options{
				Stdout: &stdout,
				Stderr: &stderr,
			})
			if code != 0 {
				t.Fatalf("%v exit = %d, want 0 (stderr=%q)", args, code, stderr.String())
			}
			var got baseline.Status
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("%v invalid JSON: %v\n%s", args, err, stdout.String())
			}
			if !got.Exists || got.Path != existingPath || got.CrumbVersion != "0.1.0" || got.SchemaVersion != 1 || got.TotalEntries != 2 {
				t.Errorf("%v got = %+v", args, got)
			}
			wantSources := []baseline.SourceCount{
				{Source: "nvm", Count: 0},
				{Source: "path", Count: 2},
			}
			if !slices.Equal(got.Sources, wantSources) {
				t.Errorf("%v sources = %+v, want %+v", args, got.Sources, wantSources)
			}
		}

		// --plain remains rejected on status.
		stdout.Reset()
		stderr.Reset()
		if code := cli.Run(t.Context(), []string{"status", "--plain"}, cli.Options{Stdout: &stdout, Stderr: &stderr}); code != 1 {
			t.Errorf("status --plain exit = %d, want 1", code)
		}
	})

	t.Run("status with missing or invalid CRUMB_CONFIG fails with exit 1", func(t *testing.T) {
		missingCfg := filepath.Join(t.TempDir(), "missing.jsonc")
		invalidCfg := filepath.Join(t.TempDir(), "invalid.jsonc")
		if err := os.WriteFile(invalidCfg, []byte(`{"unknown_key": true}`), 0o600); err != nil {
			t.Fatal(err)
		}

		for _, cfgPath := range []string{missingCfg, invalidCfg} {
			t.Setenv("CRUMB_CONFIG", cfgPath)
			var stdout, stderr bytes.Buffer
			code := cli.Run(t.Context(), []string{"status"}, cli.Options{
				Stdout: &stdout,
				Stderr: &stderr,
			})
			if code != 1 {
				t.Errorf("CRUMB_CONFIG=%s: exit = %d, want 1", cfgPath, code)
			}
			if stdout.Len() != 0 || stderr.Len() == 0 {
				t.Errorf("CRUMB_CONFIG=%s: want empty stdout and stderr error; got stdout=%q stderr=%q", cfgPath, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("corrupt or unsupported baseline fails hard on audit and status", func(t *testing.T) {
		for _, payload := range []string{
			"{invalid json",
			`{"schema_version":99,"created_at":"2026-12-11T03:00:00Z"}`,
		} {
			baselinePath := filepath.Join(t.TempDir(), "baseline.json")
			if err := os.WriteFile(baselinePath, []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}

			for _, args := range [][]string{
				{"--baseline", baselinePath},
				{"status", "--baseline", baselinePath},
			} {
				var stdout, stderr bytes.Buffer
				code := cli.Run(t.Context(), args, cli.Options{
					Stdout:     &stdout,
					Stderr:     &stderr,
					PathEnv:    t.TempDir(),
					SoftNofile: 1024,
					GOMAXPROCS: 2,
				})
				if code != 1 {
					t.Errorf("args %v payload %s: exit = %d, want 1", args, payload, code)
				}
				if stdout.Len() != 0 {
					t.Errorf("args %v payload %s: expected empty stdout, got %q", args, payload, stdout.String())
				}
				if stderr.Len() == 0 {
					t.Errorf("args %v payload %s: expected error on stderr", args, payload)
				}
			}
		}
	})

	t.Run("CRUMB_BASELINE and XDG_STATE_HOME precedence", func(t *testing.T) {
		xdgDir := t.TempDir()
		t.Setenv("XDG_STATE_HOME", xdgDir)
		envBaseline := filepath.Join(t.TempDir(), "env-baseline.json")
		t.Setenv("CRUMB_BASELINE", envBaseline)

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("init with CRUMB_BASELINE exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if _, err := os.Stat(envBaseline); err != nil {
			t.Errorf("expected baseline at CRUMB_BASELINE %q: %v", envBaseline, err)
		}
	})

	t.Run("--baseline flag overrides CRUMB_BASELINE", func(t *testing.T) {
		envBaseline := filepath.Join(t.TempDir(), "env.json")
		flagBaseline := filepath.Join(t.TempDir(), "flag.json")
		t.Setenv("CRUMB_BASELINE", envBaseline)

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "--baseline", flagBaseline}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("init --baseline exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if _, err := os.Stat(flagBaseline); err != nil {
			t.Errorf("expected baseline at flag path %q: %v", flagBaseline, err)
		}
		if _, err := os.Stat(envBaseline); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("env baseline %q should not be created when --baseline is set", envBaseline)
		}
	})

	t.Run("unreadable baseline fails hard on audit and status", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0000 permissions")
		}
		baselinePath := filepath.Join(t.TempDir(), "baseline.json")
		if err := os.WriteFile(baselinePath, []byte(`{"schema_version":1}`), 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(baselinePath, 0o600) })

		for _, args := range [][]string{
			{"--baseline", baselinePath},
			{"status", "--baseline", baselinePath},
		} {
			var stdout, stderr bytes.Buffer
			code := cli.Run(t.Context(), args, cli.Options{
				Stdout:     &stdout,
				Stderr:     &stderr,
				PathEnv:    t.TempDir(),
				SoftNofile: 1024,
				GOMAXPROCS: 2,
			})
			if code != 1 {
				t.Errorf("args %v: exit = %d, want 1", args, code)
			}
			if stdout.Len() != 0 || stderr.Len() == 0 {
				t.Errorf("args %v: want empty stdout and non-empty stderr; got stdout=%q stderr=%q", args, stdout.String(), stderr.String())
			}
		}
	})

	t.Run("init cancelled by SIGINT leaves existing baseline intact and exits 130", func(t *testing.T) {
		dir := t.TempDir()
		baselinePath := filepath.Join(dir, "baseline.json")
		orig := baseline.New(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), "0.1.0", []string{"path"}, nil)
		if err := baseline.Save(t.Context(), baselinePath, orig); err != nil {
			t.Fatal(err)
		}
		origBytes, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}

		ctx, cancel := context.WithCancelCause(t.Context())
		cancel(cli.NewSignalError(syscall.SIGINT))

		var stdout, stderr bytes.Buffer
		code := cli.Run(ctx, []string{"init", "--force", "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 130 {
			t.Errorf("init on SIGINT exit = %d, want 130", code)
		}
		afterBytes, err := os.ReadFile(baselinePath)
		if err != nil {
			t.Fatal(err)
		}
		if string(afterBytes) != string(origBytes) {
			t.Errorf("existing baseline modified on SIGINT")
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 1 || entries[0].Name() != "baseline.json" {
			t.Errorf("unexpected files left in dir: %v", entries)
		}
	})
}

func TestRunRejectsConflictingJSONAndPlainFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"--json", "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    t.TempDir(),
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 1 {
		t.Fatalf("Run(--json --plain) exit = %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("expected empty stdout, got %q", stdout.String())
	}
	if !strings.Contains(stderr.String(), "--json") || !strings.Contains(stderr.String(), "--plain") {
		t.Errorf("stderr = %q, want clear usage error mentioning --json and --plain", stderr.String())
	}
}

func TestRunJSONOutputEmptyAndPopulated(t *testing.T) {
	isolateHostEnv(t)
	t.Run("empty", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--json"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("Run(--json) exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "[]" {
			t.Errorf("stdout = %q, want []", stdout.String())
		}
		wantNotice := "crumb: no baseline found; listing all discovered entries (run 'crumb init' to create one)\n"
		if stderr.String() != wantNotice {
			t.Errorf("stderr = %q, want %q", stderr.String(), wantNotice)
		}
	})

	t.Run("populated with symlink and verbose stderr", func(t *testing.T) {
		binDir := t.TempDir()
		targetDir := t.TempDir()
		realBin := filepath.Join(targetDir, "realbin")
		if err := os.WriteFile(realBin, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		linkBin := filepath.Join(binDir, "linkbin")
		if err := os.Symlink(realBin, linkBin); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--json", "-v"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("Run(--json -v) exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "workers=") {
			t.Errorf("stderr = %q, want verbose diagnostics", stderr.String())
		}

		var entries []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &entries); err != nil {
			t.Fatalf("stdout is not valid JSON: %v\nstdout:\n%s", err, stdout.String())
		}
		if len(entries) != 1 {
			t.Fatalf("len(entries) = %d, want 1", len(entries))
		}
		e := entries[0]
		if e["source"] != "path" || e["name"] != "linkbin" || e["path"] != linkBin || e["symlink_target"] != realBin {
			t.Errorf("unexpected JSON entry: %#v", e)
		}
		if _, hasExempt := e["exempt"]; hasExempt {
			t.Errorf("exempt key unexpectedly present in JSON: %#v", e)
		}
		if mode, _ := e["mode"].(string); !strings.HasPrefix(mode, "l") {
			t.Errorf("mode = %#v, want symlink mode starting with 'l'", e["mode"])
		}
	})
}

func TestRunPlainOutputEmptyAndPopulated(t *testing.T) {
	isolateHostEnv(t)
	t.Run("empty", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--plain"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("Run(--plain) exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout = %q, want empty", stdout.String())
		}
		wantNotice := "crumb: no baseline found; listing all discovered entries (run 'crumb init' to create one)\n"
		if stderr.String() != wantNotice {
			t.Errorf("stderr = %q, want %q", stderr.String(), wantNotice)
		}
	})

	t.Run("populated", func(t *testing.T) {
		binDir := t.TempDir()
		alpha := filepath.Join(binDir, "alpha")
		beta := filepath.Join(binDir, "beta")
		for _, p := range []string{beta, alpha} {
			if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--plain"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("Run(--plain) exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		want := alpha + "\n" + beta + "\n"
		if stdout.String() != want {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
		if stderr.Len() == 0 {
			t.Errorf("expected notice on stderr, got empty")
		}
	})
}

func TestRunConfigResolutionAndValidation(t *testing.T) {
	isolateHostEnv(t)
	t.Run("missing explicit --config and CRUMB_CONFIG fail with exit 1", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		missing := filepath.Join(t.TempDir(), "missing.jsonc")

		for _, tc := range []struct {
			name string
			args []string
			env  string
		}{
			{name: "missing --config", args: []string{"--config", missing}},
			{name: "missing CRUMB_CONFIG", args: nil, env: missing},
		} {
			t.Run(tc.name, func(t *testing.T) {
				t.Setenv("CRUMB_CONFIG", tc.env)
				var stdout, stderr bytes.Buffer
				code := cli.Run(t.Context(), tc.args, cli.Options{
					Stdout:     &stdout,
					Stderr:     &stderr,
					PathEnv:    t.TempDir(),
					SoftNofile: 1024,
					GOMAXPROCS: 2,
				})
				if code != 1 {
					t.Errorf("exit = %d, want 1", code)
				}
				if stdout.Len() != 0 || stderr.Len() == 0 {
					t.Errorf("want empty stdout and error on stderr; got stdout=%q stderr=%q", stdout.String(), stderr.String())
				}
			})
		}
	})

	t.Run("config precedence and concurrency override with -j", func(t *testing.T) {
		xdgDir := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", xdgDir)
		xdgCfgDir := filepath.Join(xdgDir, "crumb")
		if err := os.MkdirAll(xdgCfgDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(xdgCfgDir, "config.jsonc"), []byte(`{"concurrency": 3}`), 0o600); err != nil {
			t.Fatal(err)
		}

		envCfg := filepath.Join(t.TempDir(), "env.jsonc")
		if err := os.WriteFile(envCfg, []byte(`{"concurrency": 5}`), 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("CRUMB_CONFIG", envCfg)

		flagCfg := filepath.Join(t.TempDir(), "flag.jsonc")
		if err := os.WriteFile(flagCfg, []byte(`{
			// config concurrency should win over CRUMB_CONFIG and XDG
			"concurrency": 6,
		}`), 0o600); err != nil {
			t.Fatal(err)
		}

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--config", flagCfg, "-v"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "workers=6") {
			t.Errorf("stderr = %q, want workers=6 from --config", stderr.String())
		}

		// CLI -j overrides config concurrency.
		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"--config", flagCfg, "-j", "2", "-v"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 4,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "workers=2") {
			t.Errorf("stderr = %q, want workers=2 from -j override", stderr.String())
		}
	})

	t.Run("invalid JSONC config fails fast with exit 1", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		cfgPath := filepath.Join(t.TempDir(), "bad.jsonc")
		if err := os.WriteFile(cfgPath, []byte(`{"unknown_key": true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--config", cfgPath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("got code=%d stdout=%q stderr=%q, want code=1 and error on stderr", code, stdout.String(), stderr.String())
		}
	})

	t.Run("sources.path.enabled=false disables path discovery", func(t *testing.T) {
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		t.Setenv("CRUMB_CONFIG", "")
		binDir := t.TempDir()
		if err := os.WriteFile(filepath.Join(binDir, "tool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cfgPath := filepath.Join(t.TempDir(), "config.jsonc")
		if err := os.WriteFile(cfgPath, []byte(`{"sources": {"path": {"enabled": false}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--config", cfgPath, "--plain"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 {
			t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("stdout = %q, want empty when path source disabled", stdout.String())
		}
	})
}

func TestRunInitAndAuditWithExemptPathsAndSources(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	exemptDir := filepath.Join(root, "exempt")
	normalDir := filepath.Join(root, "normal")
	for _, d := range []string{exemptDir, normalDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	exemptBin := filepath.Join(exemptDir, "fd")
	normalBin := filepath.Join(normalDir, "ls")
	for _, p := range []string{exemptBin, normalBin} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(root, "config.jsonc")
	cfgBody := `{
		"exempt_paths": ["` + exemptDir + `"],
		"exempt_sources": ["flatpak"]
	}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	baselinePath := filepath.Join(root, "baseline.json")
	pathEnv := strings.Join([]string{exemptDir, normalDir}, ":")

	// 1. crumb init records both exemptBin and normalBin.
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{
		"init",
		"--config", cfgPath,
		"--baseline", baselinePath,
	}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("crumb init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}

	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatalf("baseline.Load() error: %v", err)
	}
	if !b.Contains("path", exemptBin) {
		t.Errorf("baseline must record Exempt Path entry %q", exemptBin)
	}
	if !b.Contains("path", normalBin) {
		t.Errorf("baseline must record normal entry %q", normalBin)
	}

	// 2. Audit immediately after init lists Exempt Path entry without [exempt] marker.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), exemptBin) || strings.Contains(stdout.String(), "[exempt]") {
		t.Errorf("table stdout = %q, want %q without [exempt] marker", stdout.String(), exemptBin)
	}
	if strings.Contains(stdout.String(), normalBin) {
		t.Errorf("table stdout should suppress normalBin, got:\n%s", stdout.String())
	}

	// --json omits any "exempt" field.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath, "--json"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit --json exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	var jsonEntries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &jsonEntries); err != nil {
		t.Fatalf("unmarshal json: %v\n%s", err, stdout.String())
	}
	if len(jsonEntries) != 1 || jsonEntries[0]["path"] != exemptBin {
		t.Errorf("jsonEntries = %+v, want single entry %q", jsonEntries, exemptBin)
	}
	if _, hasExempt := jsonEntries[0]["exempt"]; hasExempt {
		t.Errorf("json entry must not include exempt field: %+v", jsonEntries[0])
	}

	// 3. Relative --exempt-path resolves against cwd and unions with config exempt_paths.
	t.Chdir(root)
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{
		"--config", cfgPath,
		"--baseline", baselinePath,
		"--exempt-path", "normal",
		"--plain",
	}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit with CLI --exempt-path exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	wantPlain := exemptBin + "\n" + normalBin + "\n"
	if stdout.String() != wantPlain {
		t.Errorf("stdout = %q, want %q", stdout.String(), wantPlain)
	}

	// 4. Removed --ignore-path flag is rejected on audit and init.
	for _, args := range [][]string{
		{"--ignore-path", normalDir},
		{"init", "--ignore-path", normalDir},
	} {
		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), args, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    pathEnv,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("args %v: got code=%d stdout=%q stderr=%q, want exit 1", args, code, stdout.String(), stderr.String())
		}
	}
}

func TestRunSourceFlagFilteringAndValidation(t *testing.T) {
	isolateHostEnv(t)

	t.Run("unknown source fails fast with exit 1", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--source", "unknownsrc"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 || stdout.Len() != 0 || stderr.Len() == 0 {
			t.Errorf("got code=%d stdout=%q stderr=%q, want exit 1", code, stdout.String(), stderr.String())
		}
	})

	t.Run("built-in nvm and flatpak names are recognized as valid", func(t *testing.T) {
		for _, name := range []string{"nvm", "flatpak"} {
			var stdout, stderr bytes.Buffer
			code := cli.Run(t.Context(), []string{"-s", name, "--plain"}, cli.Options{
				Stdout:     &stdout,
				Stderr:     &stderr,
				PathEnv:    t.TempDir(),
				SoftNofile: 1024,
				GOMAXPROCS: 2,
			})
			if code != 0 {
				t.Errorf("-s %s: exit = %d, want 0 (stderr=%q)", name, code, stderr.String())
			}
		}
	})

	t.Run("-s filters discovered entries and rejects init --source", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"-s", "nvm", "--plain"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
			Sources: []source.Source{
				stubSource{name: "path", entries: []model.Entry{{Source: "path", ID: "/usr/bin/ls", Name: "ls", Path: "/usr/bin/ls"}}},
				stubSource{name: "nvm", entries: []model.Entry{{Source: "nvm", ID: "/home/u/.nvm/v22/bin/node", Name: "node", Path: "/home/u/.nvm/v22/bin/node"}}},
			},
		})
		if code != 0 {
			t.Fatalf("-s nvm exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if strings.TrimSpace(stdout.String()) != "/home/u/.nvm/v22/bin/node" {
			t.Errorf("stdout = %q, want only nvm entry", stdout.String())
		}

		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"init", "--source", "path"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    t.TempDir(),
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 {
			t.Errorf("init --source exit = %d, want 1", code)
		}
	})
}

func TestRunExemptSourcesAndRejectedSubcommandFlags(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	pathEntry := filepath.Join(root, "bin", "ls")
	cfgPath := filepath.Join(root, "config.jsonc")
	cfgBody := `{
		"exempt_sources": ["path"]
	}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	baselinePath := filepath.Join(root, "baseline.json")
	b := baseline.New(time.Now(), "0.1.0", []string{"path"}, []model.Entry{
		{Source: "path", ID: pathEntry, Name: "ls", Path: pathEntry},
	})
	if err := baseline.Save(t.Context(), baselinePath, b); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
		Sources: []source.Source{
			stubSource{
				name: "path",
				entries: []model.Entry{
					{Source: "path", ID: pathEntry, Name: "ls", Path: pathEntry},
				},
			},
		},
	})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), pathEntry) || strings.Contains(stdout.String(), "[exempt]") {
		t.Errorf("stdout = %q, want %q without [exempt]", stdout.String(), pathEntry)
	}

	// Verify --exempt-path is rejected on init and removed --ignore-path is rejected on status.
	for _, args := range [][]string{
		{"--exempt-path", root, "init"},
		{"init", "--exempt-path", root},
		{"--ignore-path", root, "status"},
	} {
		stdout.Reset()
		stderr.Reset()
		if got := cli.Run(t.Context(), args, cli.Options{Stdout: &stdout, Stderr: &stderr, PathEnv: t.TempDir()}); got != 1 {
			t.Errorf("args %v: exit = %d, want 1", args, got)
		}
	}
}

func TestRunNVMSourceIntegrationVersionsActivePathAndToggle(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	nvmDir := filepath.Join(root, ".nvm")
	v22Dir := filepath.Join(nvmDir, "versions", "node", "v22.14.0")
	v20Dir := filepath.Join(nvmDir, "versions", "node", "v20.11.1")
	v22Bin := filepath.Join(v22Dir, "bin")
	v20Bin := filepath.Join(v20Dir, "bin")
	usrBin := filepath.Join(root, "usr", "bin")
	for _, d := range []string{
		v22Bin,
		filepath.Join(v22Dir, "lib", "node_modules", "typescript", "bin"),
		v20Bin,
		usrBin,
	} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeBin := func(p string) {
		t.Helper()
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeBin(filepath.Join(v22Bin, "node"))
	tscTarget := filepath.Join(v22Dir, "lib", "node_modules", "typescript", "bin", "tsc")
	writeBin(tscTarget)
	if err := os.Symlink("../lib/node_modules/typescript/bin/tsc", filepath.Join(v22Bin, "tsc")); err != nil {
		t.Fatal(err)
	}
	writeBin(filepath.Join(v20Bin, "node"))
	writeBin(filepath.Join(usrBin, "rg"))

	t.Setenv("NVM_DIR", nvmDir)
	baselinePath := filepath.Join(root, "baseline.json")

	// 1. crumb init skips specialized nvm source and snapshots only path (including active v22Bin and usrBin).
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"init", "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v22Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("crumb init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}

	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatalf("baseline.Load() error: %v", err)
	}
	if strings.Join(b.Sources, ",") != "path" {
		t.Errorf("baseline sources = %v, want [path] (nvm is never snapshotted)", b.Sources)
	}
	if b.Contains("nvm", v22Dir) || b.Contains("nvm", v20Dir) {
		t.Errorf("baseline must not contain nvm entries")
	}
	if !b.Contains("path", filepath.Join(usrBin, "rg")) {
		t.Errorf("baseline missing path entry rg")
	}

	// 2. Audit while v22.14.0 is active lists both [nvm] versions AND active v22Bin binaries under [path]
	//    (via default $NVM_DIR Exempt Path), while suppressing baselined usrBin/rg and emitting no [exempt].
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v22Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit on v22 exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"[nvm]",
		v20Dir,
		v22Dir,
		"[path]",
		filepath.Join(v22Bin, "node"),
		filepath.Join(v22Bin, "tsc"),
	} {
		if !strings.Contains(out, want) {
			t.Errorf("audit on v22 missing %q:\n%s", want, out)
		}
	}
	for _, forbidden := range []string{filepath.Join(usrBin, "rg"), filepath.Join(v20Bin, "node"), "[exempt]"} {
		if strings.Contains(out, forbidden) {
			t.Errorf("audit on v22 unexpectedly contained %q:\n%s", forbidden, out)
		}
	}

	// 3. Simulate `nvm use v20.11.1` + global CLI install: [nvm] still shows both versions;
	//    [path] switches to active v20Bin binaries (node + eslint) and no longer lists inactive v22Bin/tsc.
	eslintPath := filepath.Join(v20Bin, "eslint")
	writeBin(eslintPath)

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v20Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit after nvm use exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	out = stdout.String()
	for _, want := range []string{v20Dir, v22Dir, filepath.Join(v20Bin, "node"), eslintPath} {
		if !strings.Contains(out, want) {
			t.Errorf("audit after nvm use missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, filepath.Join(v22Bin, "tsc")) || strings.Contains(out, filepath.Join(usrBin, "rg")) {
		t.Errorf("audit after nvm use leaked inactive tsc or baselined rg:\n%s", out)
	}

	// 4. --source nvm lists only installed Node version directories (no bin/* executables or rg).
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath, "--source", "nvm", "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v20Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit -s nvm --plain exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	wantNVMPlain := v20Dir + "\n" + v22Dir + "\n"
	if stdout.String() != wantNVMPlain {
		t.Errorf("-s nvm --plain stdout = %q, want %q", stdout.String(), wantNVMPlain)
	}

	// 5. When sources.nvm.enabled = false, nvm does not run and $NVM_DIR is not auto-exempted,
	//    so baselined v22Bin entries are suppressed under [path] while unbaselined v20Bin entries appear.
	cfgPath := filepath.Join(root, "no-nvm.jsonc")
	if err := os.WriteFile(cfgPath, []byte(`{"sources": {"nvm": {"enabled": false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v22Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 || stdout.Len() != 0 {
		t.Errorf("audit with nvm disabled on baselined v22Bin got code=%d stdout=%q stderr=%q, want clean empty output", code, stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v20Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit with nvm disabled on v20Bin exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[path]") || !strings.Contains(stdout.String(), eslintPath) || strings.Contains(stdout.String(), "[nvm]") {
		t.Errorf("stdout with nvm disabled = %q, want [path] entries from active v20Bin and no [nvm]", stdout.String())
	}

	// 6. Relative NVM_DIR works without aborting filter validation, and stale nvm entries in an older
	//    baseline.json are never suppressed.
	staleBaseline := filepath.Join(root, "stale-baseline.json")
	stale := baseline.New(time.Now(), "0.1.0", []string{"nvm", "path"}, []model.Entry{
		{Source: "nvm", ID: v22Dir, Name: "v22.14.0", Path: v22Dir},
		{Source: "nvm", ID: v20Dir, Name: "v20.11.1", Path: v20Dir},
		{Source: "path", ID: filepath.Join(usrBin, "rg"), Name: "rg", Path: filepath.Join(usrBin, "rg")},
		{Source: "path", ID: filepath.Join(v22Bin, "node"), Name: "node", Path: filepath.Join(v22Bin, "node")},
	})
	if err := baseline.Save(t.Context(), staleBaseline, stale); err != nil {
		t.Fatal(err)
	}
	t.Chdir(root)
	t.Setenv("NVM_DIR", "./.nvm")
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", staleBaseline, "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    v22Bin + ":" + usrBin,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit with relative NVM_DIR and stale baseline exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	for _, want := range []string{v20Dir, v22Dir, filepath.Join(v22Bin, "node")} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("audit with stale baseline missing %q:\n%s", want, stdout.String())
		}
	}
	if strings.Contains(stdout.String(), filepath.Join(usrBin, "rg")) {
		t.Errorf("audit with stale baseline leaked baselined rg:\n%s", stdout.String())
	}
}

func TestRunFlatpakDiscoveryOwnershipBaselineAndExemptSources(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	flatpakUserDir := filepath.Join(root, "user-flatpak")
	exportsBin := filepath.Join(flatpakUserDir, "exports", "bin")
	flatpakSysDir := filepath.Join(root, "sys-flatpak")
	for _, d := range []string{binDir, exportsBin, flatpakSysDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("FLATPAK_USER_DIR", flatpakUserDir)
	t.Setenv("FLATPAK_SYSTEM_DIR", flatpakSysDir)

	// Put a real $PATH binary and an overlapping Flatpak exports/bin wrapper on $PATH.
	if err := os.WriteFile(filepath.Join(binDir, "rg"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	exportedWrapper := filepath.Join(exportsBin, "org.mozilla.firefox")
	if err := os.WriteFile(exportedWrapper, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	fakeFlatpak := filepath.Join(binDir, "flatpak")
	writeFlatpakOutput := func(tsv string) {
		t.Helper()
		script := "#!/bin/sh\ncat <<'EOF'\n" + tsv + "EOF\n"
		if err := os.WriteFile(fakeFlatpak, []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	writeFlatpakOutput(
		"org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t133.0.3\t248.3 MB\n" +
			"org.gimp.GIMP\tx86_64\tstable\tflathub\tsystem\tGIMP\t2.10.38\t12.4 kB\n",
	)

	pathEnv := binDir + ":" + exportsBin
	baselinePath := filepath.Join(root, "baseline.json")

	// 1. Audit without baseline: exports/bin is skipped by $PATH; flatpak renders non-filesystem columns.
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	out := stdout.String()
	if strings.Contains(out, exportedWrapper) {
		t.Errorf("exports/bin wrapper %q leaked into $PATH output:\n%s", exportedWrapper, out)
	}
	if !strings.Contains(out, "----------  - ") || !strings.Contains(out, "[flatpak]  org.mozilla.firefox (user, stable)") {
		t.Errorf("expected non-filesystem flatpak ls -l rendering, got:\n%s", out)
	}
	if !strings.Contains(out, "[path]") || !strings.Contains(out, filepath.Join(binDir, "rg")) {
		t.Errorf("expected rg under [path], got:\n%s", out)
	}

	// 2. --source flatpak filters output to flatpak only.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath, "--source", "flatpak", "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("-s flatpak --plain exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	wantPlain := "system/org.gimp.GIMP/x86_64/stable\nuser/org.mozilla.firefox/x86_64/stable\n"
	if stdout.String() != wantPlain {
		t.Errorf("-s flatpak --plain stdout =\n%q\nwant:\n%q", stdout.String(), wantPlain)
	}

	// 3. crumb init records only path (never flatpak) and still skips exports/bin under path.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"init", "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatalf("baseline.Load() error: %v", err)
	}
	if strings.Join(b.Sources, ",") != "path" {
		t.Errorf("baseline sources = %v, want [path] (flatpak is not snapshotted)", b.Sources)
	}
	if b.Contains("path", exportedWrapper) {
		t.Errorf("exports/bin wrapper %q leaked into baseline under path", exportedWrapper)
	}

	// 4. Flatpak is always reported live after init (no [exempt] marker), while baselined path entries stay suppressed.
	writeFlatpakOutput(
		"org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t134.0.0\t250.0 MB\n" +
			"org.gimp.GIMP\tx86_64\tstable\tflathub\tsystem\tGIMP\t2.10.38\t12.4 kB\n",
	)
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit after init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "org.mozilla.firefox (user, stable)\n") || !strings.Contains(stdout.String(), "org.gimp.GIMP (system, stable)\n") {
		t.Errorf("expected live flatpak entries without [exempt], got:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "[path]") || strings.Contains(stdout.String(), "[exempt]") {
		t.Errorf("stdout leaked baselined path or [exempt] marker:\n%s", stdout.String())
	}

	// 5. Installing a new branch appears alongside existing apps, and exempt_sources:["flatpak"] is accepted cleanly.
	writeFlatpakOutput(
		"org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t134.0.0\t250.0 MB\n" +
			"org.mozilla.firefox\tx86_64\tbeta\tflathub-beta\tuser\tFirefox Beta\t135.0b1\t\n" +
			"org.gimp.GIMP\tx86_64\tstable\tflathub\tsystem\tGIMP\t2.10.38\t12.4 kB\n",
	)
	cfgPath := filepath.Join(root, "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte(`{"exempt_sources": ["flatpak"]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit with exempt_sources exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "org.mozilla.firefox (user, stable)\n") || !strings.Contains(stdout.String(), "org.mozilla.firefox (user, beta)\n") {
		t.Errorf("expected all flatpak apps without [exempt], got:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), "[exempt]") {
		t.Errorf("unexpected [exempt] marker in stdout:\n%s", stdout.String())
	}

	// 6. Stale flatpak entries in an older baseline.json are never suppressed.
	stalePath := filepath.Join(root, "stale-flatpak-baseline.json")
	staleBase := baseline.New(time.Now(), "0.1.0", []string{"flatpak", "path"}, []model.Entry{
		{Source: "flatpak", ID: "user/org.mozilla.firefox/x86_64/stable", Name: "org.mozilla.firefox"},
		{Source: "path", ID: filepath.Join(binDir, "rg"), Name: "rg", Path: filepath.Join(binDir, "rg")},
	})
	if err := baseline.Save(t.Context(), stalePath, staleBase); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--baseline", stalePath, "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit with stale flatpak baseline exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "user/org.mozilla.firefox/x86_64/stable") {
		t.Errorf("stale baselined flatpak was suppressed:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), filepath.Join(binDir, "rg")) {
		t.Errorf("baselined rg leaked:\n%s", stdout.String())
	}
}

func TestRunFlatpakDisabledAllowsPathScanAndPartialFailureExitCodes(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	flatpakUserDir := filepath.Join(root, "user-flatpak")
	exportsBin := filepath.Join(flatpakUserDir, "exports", "bin")
	for _, d := range []string{binDir, exportsBin} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("FLATPAK_USER_DIR", flatpakUserDir)
	t.Setenv("FLATPAK_SYSTEM_DIR", filepath.Join(root, "sys-flatpak"))

	if err := os.WriteFile(filepath.Join(binDir, "rg"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	exportedWrapper := filepath.Join(exportsBin, "org.mozilla.firefox")
	if err := os.WriteFile(exportedWrapper, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Failing fake flatpak script.
	if err := os.WriteFile(filepath.Join(binDir, "flatpak"), []byte("#!/bin/sh\necho 'flatpak failed' >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	pathEnv := binDir + ":" + exportsBin

	// 1. When sources.flatpak.enabled=false, flatpak does not run and $PATH scans exports/bin.
	cfgPath := filepath.Join(root, "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte(`{"sources": {"flatpak": {"enabled": false}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"--config", cfgPath, "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("disabled flatpak exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), exportedWrapper) {
		t.Errorf("expected %q discovered by $PATH when flatpak disabled, got:\n%s", exportedWrapper, stdout.String())
	}

	// 2. When flatpak is enabled and fails while path succeeds: audit exits 2, init exits 1.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 2 {
		t.Fatalf("partial failure audit exit = %d, want 2 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), filepath.Join(binDir, "rg")) {
		t.Errorf("expected path entry in partial failure stdout, got:\n%s", stdout.String())
	}
	if strings.Contains(stdout.String(), exportedWrapper) {
		t.Errorf("exports/bin wrapper %q leaked into [path] when flatpak failed:\n%s", exportedWrapper, stdout.String())
	}
	if !strings.Contains(stderr.String(), "flatpak failed") {
		t.Errorf("expected flatpak stderr in partial failure stderr, got:\n%s", stderr.String())
	}

	// Init skips specialized flatpak source, so it succeeds and snapshots path (still skipping exports/bin).
	baselinePath := filepath.Join(root, "baseline.json")
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"init", "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("init with failing flatpak exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatalf("baseline.Load() error: %v", err)
	}
	if b.Contains("path", exportedWrapper) {
		t.Errorf("exports/bin wrapper %q leaked into baseline under path", exportedWrapper)
	}
}

func TestRunSourcesCommand(t *testing.T) {
	isolateHostEnv(t)

	t.Run("lists built-in and plugin sources in table and JSON formats", func(t *testing.T) {
		cfgPath := filepath.Join(t.TempDir(), "config.jsonc")
		cfgBody := `{
			"exempt_sources": ["flatpak", "cargo"],
			"sources": {
				"nvm": { "enabled": false }
			},
			"plugins": [
				{
					"name": "cargo",
					"command": ["/usr/bin/env", "cargo-plugin"],
					"timeout": "5s"
				},
				{
					"name": "pipx",
					"command": ["~/bin/pipx-plugin"],
					"enabled": false
				}
			]
		}`
		if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
			t.Fatal(err)
		}

		// Table output
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"sources", "--config", cfgPath}, cli.Options{
			Stdout: &stdout,
			Stderr: &stderr,
		})
		if code != 0 {
			t.Fatalf("crumb sources exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		if stderr.Len() != 0 {
			t.Errorf("unexpected stderr: %q", stderr.String())
		}
		out := stdout.String()
		for _, want := range []string{"cargo", "plugin", "flatpak", "builtin", "nvm", "disabled", "path", "enabled", "pipx", "yes", "no"} {
			if !strings.Contains(out, want) {
				t.Errorf("sources table missing %q:\n%s", want, out)
			}
		}

		// JSON output (both `crumb sources --json` and `crumb --json sources`)
		for _, args := range [][]string{
			{"sources", "--config", cfgPath, "--json"},
			{"--config", cfgPath, "--json", "sources"},
		} {
			stdout.Reset()
			stderr.Reset()
			code = cli.Run(t.Context(), args, cli.Options{
				Stdout: &stdout,
				Stderr: &stderr,
			})
			if code != 0 {
				t.Fatalf("%v exit = %d, want 0 (stderr=%q)", args, code, stderr.String())
			}
			var got []map[string]any
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
				t.Fatalf("%v invalid JSON: %v\n%s", args, err, stdout.String())
			}
			if len(got) != 5 {
				t.Fatalf("%v len = %d, want 5 (%+v)", args, len(got), got)
			}
			byName := make(map[string]map[string]any, len(got))
			for _, item := range got {
				name, _ := item["name"].(string)
				byName[name] = item
			}
			if byName["cargo"]["type"] != "plugin" || byName["cargo"]["enabled"] != true || byName["cargo"]["exempt"] != true {
				t.Errorf("cargo = %+v", byName["cargo"])
			}
			if byName["pipx"]["type"] != "plugin" || byName["pipx"]["enabled"] != false || byName["pipx"]["exempt"] != false {
				t.Errorf("pipx = %+v", byName["pipx"])
			}
			if byName["nvm"]["type"] != "builtin" || byName["nvm"]["enabled"] != false || byName["nvm"]["exempt"] != true {
				t.Errorf("nvm = %+v", byName["nvm"])
			}
			if byName["flatpak"]["type"] != "builtin" || byName["flatpak"]["enabled"] != true || byName["flatpak"]["exempt"] != true {
				t.Errorf("flatpak = %+v", byName["flatpak"])
			}
			if byName["path"]["type"] != "builtin" || byName["path"]["enabled"] != true || byName["path"]["exempt"] != false {
				t.Errorf("path = %+v", byName["path"])
			}
		}
	})

	t.Run("rejects incompatible flags and invalid config", func(t *testing.T) {
		for _, args := range [][]string{
			{"sources", "--plain"},
			{"--plain", "sources"},
			{"--all", "sources"},
			{"--ignore-path", "/tmp", "sources"},
			{"--exempt-path", "/tmp", "sources"},
			{"--source", "path", "sources"},
			{"sources", "--config", filepath.Join(t.TempDir(), "missing.jsonc")},
			{"sources", "extra-arg"},
		} {
			var stdout, stderr bytes.Buffer
			code := cli.Run(t.Context(), args, cli.Options{
				Stdout: &stdout,
				Stderr: &stderr,
			})
			if code != 1 || stdout.Len() != 0 || stderr.Len() == 0 {
				t.Errorf("args %v: got code=%d stdout=%q stderr=%q, want exit 1", args, code, stdout.String(), stderr.String())
			}
		}
	})
}

func TestRunPluginEndToEndDedupFilterAndFailureModes(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	pathDir := filepath.Join(root, "pathbin")
	shadowDir := filepath.Join(root, "shadowbin")
	exemptDir := filepath.Join(root, "exempt")
	for _, d := range []string{pathDir, shadowDir, exemptDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	sharedTool := filepath.Join(pathDir, "cargo-fmt")
	shadowTool := filepath.Join(shadowDir, "cargo-fmt")
	pathOnlyTool := filepath.Join(pathDir, "ls")
	exemptTool := filepath.Join(exemptDir, "keep")
	for _, p := range []string{sharedTool, shadowTool, pathOnlyTool, exemptTool} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	pluginScript := filepath.Join(root, "cargo-plugin.sh")
	scriptBody := "#!/bin/sh\n" +
		"echo 'plugin diagnostic line' >&2\n" +
		"printf '{\"path\":\"" + sharedTool + "\"}\\n'\n" +
		"printf '{\"path\":\"" + exemptTool + "\"}\\n'\n" +
		"printf '{\"id\":\"nonfs-1\",\"name\":\"cargo-meta\",\"metadata\":{\"kind\":\"meta\"}}\\n'\n"
	if err := os.WriteFile(pluginScript, []byte(scriptBody), 0o755); err != nil {
		t.Fatal(err)
	}

	failingScript := filepath.Join(root, "broken-plugin.sh")
	if err := os.WriteFile(failingScript, []byte("#!/bin/sh\necho 'broken stderr' >&2\nexit 3\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(root, "config.jsonc")
	cfgBody := `{
		"exempt_paths": ["` + exemptDir + `"],
		"plugins": [
			{
				"name": "cargo",
				"command": ["` + pluginScript + `"]
			}
		]
	}`
	if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
		t.Fatal(err)
	}

	baselinePath := filepath.Join(root, "baseline.json")
	pathEnv := pathDir + ":" + shadowDir

	// 1. crumb init records plugin entries and drops duplicate path entry for sharedTool.
	var stdout, stderr bytes.Buffer
	code := cli.Run(t.Context(), []string{"init", "--config", cfgPath, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("init exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}

	b, err := baseline.Load(baselinePath)
	if err != nil {
		t.Fatalf("baseline.Load() error: %v", err)
	}
	if !b.Contains("cargo", sharedTool) || b.Contains("path", sharedTool) {
		t.Errorf("sharedTool ownership wrong in baseline: cargo=%v path=%v", b.Contains("cargo", sharedTool), b.Contains("path", sharedTool))
	}
	if !b.Contains("path", shadowTool) || !b.Contains("path", pathOnlyTool) {
		t.Errorf("baseline missing shadowTool or pathOnlyTool")
	}
	if !b.Contains("cargo", exemptTool) || !b.Contains("cargo", "nonfs-1") {
		t.Errorf("baseline missing exemptTool or nonfs-1")
	}

	// 2. Audit after init lists only exemptTool (without [exempt]), suppresses baselined entries,
	//    and surfaces verbose plugin stderr when -v is set.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath, "-v"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "[cargo]") || !strings.Contains(stdout.String(), exemptTool) || strings.Contains(stdout.String(), "[exempt]") {
		t.Errorf("audit stdout = %q, want exempt cargo entry %q without [exempt]", stdout.String(), exemptTool)
	}
	if strings.Contains(stdout.String(), sharedTool) || strings.Contains(stdout.String(), "nonfs-1") {
		t.Errorf("audit stdout leaked suppressed entries:\n%s", stdout.String())
	}
	if !strings.Contains(stderr.String(), "plugin diagnostic line") {
		t.Errorf("verbose stderr = %q, want plugin stderr diagnostic", stderr.String())
	}

	// 3. --source cargo --all --json verifies deduplicated & non-filesystem entries + metadata.
	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath, "-s", "cargo", "-a", "--json"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathEnv,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 0 {
		t.Fatalf("audit -s cargo -a --json exit = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	var jsonEntries []map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &jsonEntries); err != nil {
		t.Fatalf("Unmarshal() error: %v\n%s", err, stdout.String())
	}
	if len(jsonEntries) != 3 {
		t.Fatalf("len(jsonEntries) = %d (%+v), want 3 (sharedTool, exemptTool, nonfs-1)", len(jsonEntries), jsonEntries)
	}

	// 4. Partial failure (path succeeds, broken plugin fails -> exit 2) vs all-failed (exit 1) vs init abort (exit 1).
	brokenCfg := filepath.Join(root, "broken-config.jsonc")
	brokenBody := `{
		"plugins": [
			{"name": "broken", "command": ["` + failingScript + `"]}
		]
	}`
	if err := os.WriteFile(brokenCfg, []byte(brokenBody), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", brokenCfg, "--plain"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 2 {
		t.Fatalf("partial failure audit exit = %d, want 2 (stderr=%q)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), pathOnlyTool) {
		t.Errorf("partial failure stdout = %q, want path entries", stdout.String())
	}
	if !strings.Contains(stderr.String(), "broken stderr") {
		t.Errorf("partial failure stderr = %q, want plugin stderr", stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"--config", brokenCfg, "-s", "broken"}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 1 || stdout.Len() != 0 {
		t.Errorf("all-failed audit got code=%d stdout=%q, want exit 1 and empty stdout", code, stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	code = cli.Run(t.Context(), []string{"init", "--force", "--config", brokenCfg, "--baseline", baselinePath}, cli.Options{
		Stdout:     &stdout,
		Stderr:     &stderr,
		PathEnv:    pathDir,
		SoftNofile: 1024,
		GOMAXPROCS: 2,
	})
	if code != 1 {
		t.Errorf("init with broken plugin exit = %d, want 1", code)
	}
}

func TestRunMultiSourceEcosystemHealthyAndErrUnavailable(t *testing.T) {
	t.Run("healthy run across path nvm flatpak and custom plugin", func(t *testing.T) {
		isolateHostEnv(t)

		root := t.TempDir()
		usrBin := filepath.Join(root, "usr", "bin")
		cargoBin := filepath.Join(root, "cargo", "bin")
		nvmDir := filepath.Join(root, ".nvm")
		nvmV22Bin := filepath.Join(nvmDir, "versions", "node", "v22.14.0", "bin")
		flatpakUserDir := filepath.Join(root, "user-flatpak")
		exportsBin := filepath.Join(flatpakUserDir, "exports", "bin")
		flatpakSysDir := filepath.Join(root, "sys-flatpak")
		for _, d := range []string{usrBin, cargoBin, nvmV22Bin, exportsBin, flatpakSysDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		writeExec := func(p, body string) {
			t.Helper()
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		writeExec(filepath.Join(usrBin, "rg"), "#!/bin/sh\n")
		writeExec(filepath.Join(nvmV22Bin, "node"), "#!/bin/sh\n")
		writeExec(filepath.Join(cargoBin, "bat"), "#!/bin/sh\n")
		writeExec(filepath.Join(exportsBin, "org.mozilla.firefox"), "#!/bin/sh\n")

		flatpakBin := filepath.Join(usrBin, "flatpak")
		flatpakTSV := filepath.Join(root, "flatpak.tsv")
		if err := os.WriteFile(flatpakTSV, []byte("org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t133.0\t240.0 MB\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeExec(flatpakBin, "#!/bin/sh\ncat '"+flatpakTSV+"'\n")

		pluginList := filepath.Join(root, "cargo.ndjson")
		if err := os.WriteFile(pluginList, []byte("{\"path\":\""+filepath.Join(cargoBin, "bat")+"\"}\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pluginScript := filepath.Join(root, "cargo-plugin.sh")
		writeExec(pluginScript, "#!/bin/sh\ncat '"+pluginList+"'\n")

		t.Setenv("NVM_DIR", nvmDir)
		t.Setenv("FLATPAK_USER_DIR", flatpakUserDir)
		t.Setenv("FLATPAK_SYSTEM_DIR", flatpakSysDir)

		cfgPath := filepath.Join(root, "config.jsonc")
		cfgBody := `{
			"concurrency": 2,
			"plugins": [
				{"name": "cargo", "command": ["` + pluginScript + `"]}
			]
		}`
		if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
			t.Fatal(err)
		}

		baselinePath := filepath.Join(root, "baseline.json")
		pathEnv := strings.Join([]string{usrBin, cargoBin, nvmV22Bin, exportsBin}, ":")

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "--config", cfgPath, "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    pathEnv,
			SoftNofile: 1024,
			GOMAXPROCS: 4,
		})
		if code != 0 {
			t.Fatalf("init exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}

		b, err := baseline.Load(baselinePath)
		if err != nil {
			t.Fatalf("baseline.Load() error: %v", err)
		}
		wantSources := []string{"cargo", "path"}
		if len(b.Sources) != len(wantSources) {
			t.Fatalf("b.Sources = %v, want %v", b.Sources, wantSources)
		}
		for i, s := range wantSources {
			if b.Sources[i] != s {
				t.Errorf("b.Sources[%d] = %q, want %q", i, b.Sources[i], s)
			}
		}
		if !b.Contains("cargo", filepath.Join(cargoBin, "bat")) || b.Contains("path", filepath.Join(cargoBin, "bat")) {
			t.Errorf("cargo should own bat in baseline")
		}
		if b.Contains("path", filepath.Join(exportsBin, "org.mozilla.firefox")) {
			t.Errorf("exports/bin wrapper leaked into baseline under path")
		}

		// Post-init audit emits live flatpak + nvm version + active $NVM_DIR path binaries,
		// while suppressing baselined cargo/bat and usrBin/rg.
		nvmV22Dir := filepath.Dir(nvmV22Bin)
		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath, "--json"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    pathEnv,
			SoftNofile: 1024,
			GOMAXPROCS: 4,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("post-init audit got code=%d stdout=%q stderr=%q", code, stdout.String(), stderr.String())
		}
		var baseAuditEntries []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &baseAuditEntries); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		if len(baseAuditEntries) != 3 {
			t.Fatalf("post-init audit got %d entries (%+v), want 3 (flatpak:firefox, nvm:v22.14.0, path:v22/bin/node)", len(baseAuditEntries), baseAuditEntries)
		}

		// Add new drift across all 4 ecosystems and verify canonical order + tags.
		writeExec(filepath.Join(usrBin, "fd"), "#!/bin/sh\n")
		writeExec(filepath.Join(nvmV22Bin, "tsc"), "#!/bin/sh\n")
		writeExec(filepath.Join(cargoBin, "eza"), "#!/bin/sh\n")
		if err := os.WriteFile(pluginList, []byte(
			"{\"path\":\""+filepath.Join(cargoBin, "bat")+"\"}\n"+
				"{\"path\":\""+filepath.Join(cargoBin, "eza")+"\"}\n",
		), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(flatpakTSV, []byte(
			"org.mozilla.firefox\tx86_64\tstable\tflathub\tuser\tFirefox\t133.0\t240.0 MB\n"+
				"org.gimp.GIMP\tx86_64\tstable\tflathub\tsystem\tGIMP\t2.10.38\t12.0 kB\n",
		), 0o600); err != nil {
			t.Fatal(err)
		}

		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath, "--json"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    pathEnv,
			SoftNofile: 1024,
			GOMAXPROCS: 4,
		})
		if code != 0 {
			t.Fatalf("drift audit exit = %d, want 0 (stderr=%q)", code, stderr.String())
		}
		var items []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
			t.Fatalf("invalid json: %v\n%s", err, stdout.String())
		}
		wantPairs := [][2]string{
			{"cargo", filepath.Join(cargoBin, "eza")},
			{"flatpak", "system/org.gimp.GIMP/x86_64/stable"},
			{"flatpak", "user/org.mozilla.firefox/x86_64/stable"},
			{"nvm", nvmV22Dir},
			{"path", filepath.Join(nvmV22Bin, "node")},
			{"path", filepath.Join(nvmV22Bin, "tsc")},
			{"path", filepath.Join(usrBin, "fd")},
		}
		if len(items) != len(wantPairs) {
			t.Fatalf("got %d entries (%+v), want %d", len(items), items, len(wantPairs))
		}
		for i, w := range wantPairs {
			if items[i]["source"] != w[0] || items[i]["id"] != w[1] {
				t.Errorf("items[%d] = (%v, %v), want (%s, %s)", i, items[i]["source"], items[i]["id"], w[0], w[1])
			}
		}
	})

	t.Run("init omits ErrUnavailable built-ins and succeeds even when all sources unavailable", func(t *testing.T) {
		isolateHostEnv(t)

		root := t.TempDir()
		binDir := filepath.Join(root, "bin")
		if err := os.MkdirAll(binDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(binDir, "ls"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		pluginScript := filepath.Join(root, "cargo.sh")
		if err := os.WriteFile(pluginScript, []byte("#!/bin/sh\nprintf '{\"id\":\"c1\",\"name\":\"c1\"}\\n'\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		cfgPath := filepath.Join(root, "config.jsonc")
		if err := os.WriteFile(cfgPath, []byte(`{"plugins":[{"name":"cargo","command":["`+pluginScript+`"]}]}`), 0o600); err != nil {
			t.Fatal(err)
		}
		baselinePath := filepath.Join(root, "baseline.json")

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"init", "--config", cfgPath, "--baseline", baselinePath}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("init exit=%d stderr=%q, want 0 and empty stderr", code, stderr.String())
		}

		b, err := baseline.Load(baselinePath)
		if err != nil {
			t.Fatalf("baseline.Load() error: %v", err)
		}
		want := []string{"cargo", "path"}
		if len(b.Sources) != len(want) || b.Sources[0] != want[0] || b.Sources[1] != want[1] {
			t.Errorf("b.Sources = %v, want %v (nvm and flatpak omitted)", b.Sources, want)
		}

		// When path is disabled and nvm+flatpak are ErrUnavailable, init & audit both succeed cleanly.
		noPathCfg := filepath.Join(root, "nopath.jsonc")
		if err := os.WriteFile(noPathCfg, []byte(`{"sources":{"path":{"enabled":false}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		emptyBase := filepath.Join(root, "empty-baseline.json")
		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"init", "--config", noPathCfg, "--baseline", emptyBase}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 || stderr.Len() != 0 {
			t.Fatalf("all-unavailable init exit=%d stderr=%q, want 0", code, stderr.String())
		}
		eb, err := baseline.Load(emptyBase)
		if err != nil {
			t.Fatalf("baseline.Load(emptyBase) error: %v", err)
		}
		if len(eb.Sources) != 0 || len(eb.Entries) != 0 {
			t.Errorf("expected empty sources/entries, got sources=%v entries=%v", eb.Sources, eb.Entries)
		}

		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"--config", noPathCfg, "--baseline", emptyBase}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    binDir,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 0 || stdout.Len() != 0 || stderr.Len() != 0 {
			t.Errorf("all-unavailable audit got code=%d stdout=%q stderr=%q, want 0 empty", code, stdout.String(), stderr.String())
		}
	})
}

func TestRunInitAllOrNothingFailureModes(t *testing.T) {
	isolateHostEnv(t)

	root := t.TempDir()
	binDir := filepath.Join(root, "bin")
	if err := os.MkdirAll(binDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(binDir, "oktool"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	writeScript := func(name, body string) string {
		t.Helper()
		p := filepath.Join(root, name)
		if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}

	timeoutScript := writeScript("timeout.sh", "#!/bin/sh\nsleep 2\n")
	exitScript := writeScript("nonzero.sh", "#!/bin/sh\necho 'nonzero failure detail' >&2\nexit 4\n")
	badNDJSONScript := writeScript("badjson.sh", "#!/bin/sh\nprintf '{not json\n'\n")
	oversizeLineScript := writeScript("longline.sh", "#!/bin/sh\nprintf '{\"name\":\"'\nhead -c 1048600 /dev/zero | tr '\\0' 'a'\nprintf '\"}\\n'\n")
	failingFlatpak := filepath.Join(binDir, "flatpak")
	if err := os.WriteFile(failingFlatpak, []byte("#!/bin/sh\necho 'flatpak boom' >&2\nexit 2\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	baselinePath := filepath.Join(root, "baseline.json")
	orig := baseline.New(time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC), "0.1.0", []string{"path"}, []model.Entry{
		{Source: "path", ID: "/usr/bin/orig", Name: "orig", Path: "/usr/bin/orig"},
	})
	if err := baseline.Save(t.Context(), baselinePath, orig); err != nil {
		t.Fatal(err)
	}
	origBytes, err := os.ReadFile(baselinePath)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name       string
		cfgJSON    string
		pathEnv    string
		wantErrors []string
	}{
		{
			name:       "plugin timeout",
			cfgJSON:    `{"sources":{"flatpak":{"enabled":false}},"plugins":[{"name":"slow","command":["` + timeoutScript + `"],"timeout":"100ms"}]}`,
			pathEnv:    binDir,
			wantErrors: []string{"source slow:", "timed out"},
		},
		{
			name:       "plugin non-zero exit",
			cfgJSON:    `{"sources":{"flatpak":{"enabled":false}},"plugins":[{"name":"broken","command":["` + exitScript + `"]}]}`,
			pathEnv:    binDir,
			wantErrors: []string{"source broken:", "nonzero failure detail"},
		},
		{
			name:       "missing custom plugin binary",
			cfgJSON:    `{"sources":{"flatpak":{"enabled":false}},"plugins":[{"name":"missing","command":["` + filepath.Join(root, "does-not-exist") + `"]}]}`,
			pathEnv:    binDir,
			wantErrors: []string{"source missing:"},
		},
		{
			name:       "malformed NDJSON",
			cfgJSON:    `{"sources":{"flatpak":{"enabled":false}},"plugins":[{"name":"badjson","command":["` + badNDJSONScript + `"]}]}`,
			pathEnv:    binDir,
			wantErrors: []string{"source badjson:", "line 1"},
		},
		{
			name:       "stdout line cap exceeded",
			cfgJSON:    `{"sources":{"flatpak":{"enabled":false}},"plugins":[{"name":"longline","command":["` + oversizeLineScript + `"]}]}`,
			pathEnv:    binDir,
			wantErrors: []string{"source longline:", "1 MiB"},
		},
		{
			name:       "multiple failing sources prints all errors",
			cfgJSON:    `{"plugins":[{"name":"broken","command":["` + exitScript + `"]},{"name":"badjson","command":["` + badNDJSONScript + `"]}]}`,
			pathEnv:    binDir,
			wantErrors: []string{"source broken:", "nonzero failure detail", "source badjson:", "line 1"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(root, strings.ReplaceAll(tc.name, " ", "_")+".jsonc")
			if err := os.WriteFile(cfgPath, []byte(tc.cfgJSON), 0o600); err != nil {
				t.Fatal(err)
			}

			var stdout, stderr bytes.Buffer
			code := cli.Run(t.Context(), []string{"init", "--force", "--config", cfgPath, "--baseline", baselinePath}, cli.Options{
				Stdout:     &stdout,
				Stderr:     &stderr,
				PathEnv:    tc.pathEnv,
				SoftNofile: 1024,
				GOMAXPROCS: 2,
			})
			if code != 1 {
				t.Fatalf("init exit = %d, want 1 (stderr=%q)", code, stderr.String())
			}
			if stdout.Len() != 0 {
				t.Errorf("expected empty stdout on failed init, got %q", stdout.String())
			}
			for _, want := range tc.wantErrors {
				if !strings.Contains(stderr.String(), want) {
					t.Errorf("stderr = %q, missing %q", stderr.String(), want)
				}
			}
			afterBytes, err := os.ReadFile(baselinePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(afterBytes) != string(origBytes) {
				t.Errorf("baseline.json was modified despite init failure")
			}
		})
	}
}

func TestRunAuditPartialFailureTotalFailureAndPathOwnerExclusions(t *testing.T) {
	t.Run("partial failure across path nvm cargo and failing flatpak and broken plugin", func(t *testing.T) {
		isolateHostEnv(t)

		root := t.TempDir()
		usrBin := filepath.Join(root, "usr", "bin")
		cargoBin := filepath.Join(root, "cargo", "bin")
		nvmDir := filepath.Join(root, ".nvm")
		nvmV22Bin := filepath.Join(nvmDir, "versions", "node", "v22.14.0", "bin")
		flatpakUserDir := filepath.Join(root, "user-flatpak")
		exportsBin := filepath.Join(flatpakUserDir, "exports", "bin")
		flatpakSysDir := filepath.Join(root, "sys-flatpak")
		for _, d := range []string{usrBin, cargoBin, nvmV22Bin, exportsBin, flatpakSysDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		writeExec := func(p, body string) {
			t.Helper()
			if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}

		basePathBin := filepath.Join(usrBin, "basepath")
		newPathBin := filepath.Join(usrBin, "newpath")
		baseNVMBin := filepath.Join(nvmV22Bin, "node")
		newNVMBin := filepath.Join(nvmV22Bin, "tsc")
		sharedCargoBin := filepath.Join(cargoBin, "eza")
		exportedWrapper := filepath.Join(exportsBin, "org.mozilla.firefox")

		for _, p := range []string{basePathBin, newPathBin, baseNVMBin, newNVMBin, sharedCargoBin, exportedWrapper} {
			writeExec(p, "#!/bin/sh\n")
		}
		flatpakBin := filepath.Join(usrBin, "flatpak")
		writeExec(flatpakBin, "#!/bin/sh\necho 'flatpak crashed' >&2\nexit 1\n")

		cargoScript := filepath.Join(root, "cargo.sh")
		writeExec(cargoScript, "#!/bin/sh\nprintf '{\"path\":\""+sharedCargoBin+"\"}\\n'\n")
		brokenScript := filepath.Join(root, "broken.sh")
		writeExec(brokenScript, "#!/bin/sh\necho 'broken plugin died' >&2\nexit 5\n")

		t.Setenv("NVM_DIR", nvmDir)
		t.Setenv("FLATPAK_USER_DIR", flatpakUserDir)
		t.Setenv("FLATPAK_SYSTEM_DIR", flatpakSysDir)

		baselinePath := filepath.Join(root, "baseline.json")
		b := baseline.New(time.Now(), "0.1.0", []string{"cargo", "flatpak", "nvm", "path"}, []model.Entry{
			{Source: "path", ID: basePathBin, Name: "basepath", Path: basePathBin},
			{Source: "path", ID: flatpakBin, Name: "flatpak", Path: flatpakBin},
			{Source: "nvm", ID: baseNVMBin, Name: "node", Path: baseNVMBin},
		})
		if err := baseline.Save(t.Context(), baselinePath, b); err != nil {
			t.Fatal(err)
		}

		cfgPath := filepath.Join(root, "config.jsonc")
		cfgBody := `{
			"concurrency": 2,
			"plugins": [
				{"name": "cargo", "command": ["` + cargoScript + `"]},
				{"name": "broken", "command": ["` + brokenScript + `"]}
			]
		}`
		if err := os.WriteFile(cfgPath, []byte(cfgBody), 0o600); err != nil {
			t.Fatal(err)
		}

		pathEnv := strings.Join([]string{usrBin, cargoBin, nvmV22Bin, exportsBin}, ":")
		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--config", cfgPath, "--baseline", baselinePath, "--json"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    pathEnv,
			SoftNofile: 1024,
			GOMAXPROCS: 4,
		})
		if code != 2 {
			t.Fatalf("partial failure audit exit = %d, want 2 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "flatpak crashed") || !strings.Contains(stderr.String(), "broken plugin died") {
			t.Errorf("stderr = %q, want both failing source errors", stderr.String())
		}

		var items []map[string]any
		if err := json.Unmarshal(stdout.Bytes(), &items); err != nil {
			t.Fatalf("stdout invalid JSON: %v\n%s", err, stdout.String())
		}
		nvmV22Dir := filepath.Dir(nvmV22Bin)
		want := [][2]string{
			{"cargo", sharedCargoBin},
			{"nvm", nvmV22Dir},
			{"path", baseNVMBin},
			{"path", newNVMBin},
			{"path", newPathBin},
		}
		if len(items) != len(want) {
			t.Fatalf("got %d items (%+v), want %d", len(items), items, len(want))
		}
		for i, w := range want {
			if items[i]["source"] != w[0] || items[i]["id"] != w[1] {
				t.Errorf("items[%d] = (%v, %v), want (%s, %s)", i, items[i]["source"], items[i]["id"], w[0], w[1])
			}
		}

		// Total failure (path disabled, nvm unavailable, flatpak + broken fail) -> empty stdout (even --json), exit 1.
		totalFailCfg := filepath.Join(root, "total-fail.jsonc")
		totalFailBody := `{
			"sources": {"path": {"enabled": false}, "nvm": {"enabled": false}},
			"plugins": [{"name": "broken", "command": ["` + brokenScript + `"]}]
		}`
		if err := os.WriteFile(totalFailCfg, []byte(totalFailBody), 0o600); err != nil {
			t.Fatal(err)
		}
		stdout.Reset()
		stderr.Reset()
		code = cli.Run(t.Context(), []string{"--config", totalFailCfg, "--baseline", baselinePath, "--json"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    pathEnv,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 1 {
			t.Fatalf("total failure audit exit = %d, want 1 (stderr=%q)", code, stderr.String())
		}
		if stdout.Len() != 0 {
			t.Errorf("total failure must emit empty stdout even with --json, got %q", stdout.String())
		}
		if !strings.Contains(stderr.String(), "flatpak crashed") || !strings.Contains(stderr.String(), "broken plugin died") {
			t.Errorf("total failure stderr = %q, want both failing source errors", stderr.String())
		}
	})

	t.Run("failing nvm source exits 2 while $PATH still discovers active nvm executables and other path entries", func(t *testing.T) {
		isolateHostEnv(t)

		root := t.TempDir()
		usrBin := filepath.Join(root, "usr", "bin")
		nvmDir := filepath.Join(root, ".nvm")
		nvmVersions := filepath.Join(nvmDir, "versions")
		nvmActiveBin := filepath.Join(nvmDir, "current", "bin")
		for _, d := range []string{usrBin, nvmVersions, nvmActiveBin} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		// Self-referencing symlink at versions/node triggers ELOOP in os.ReadDir, failing nvm.Discover.
		if err := os.Symlink("node", filepath.Join(nvmVersions, "node")); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(nvmActiveBin, "node"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(usrBin, "rg"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		t.Setenv("NVM_DIR", nvmDir)

		var stdout, stderr bytes.Buffer
		code := cli.Run(t.Context(), []string{"--plain"}, cli.Options{
			Stdout:     &stdout,
			Stderr:     &stderr,
			PathEnv:    nvmActiveBin + ":" + usrBin,
			SoftNofile: 1024,
			GOMAXPROCS: 2,
		})
		if code != 2 {
			t.Fatalf("audit with failing nvm exit = %d, want 2 (stderr=%q)", code, stderr.String())
		}
		if !strings.Contains(stderr.String(), "source nvm:") {
			t.Errorf("stderr = %q, want nvm source error", stderr.String())
		}
		wantPlain := filepath.Join(nvmActiveBin, "node") + "\n" + filepath.Join(usrBin, "rg") + "\n"
		if stdout.String() != wantPlain {
			t.Errorf("stdout = %q, want %q", stdout.String(), wantPlain)
		}
	})
}
