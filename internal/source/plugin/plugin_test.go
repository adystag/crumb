package plugin_test

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/source/plugin"
)

func TestMain(m *testing.M) {
	if os.Getenv("CRUMB_TEST_PLUGIN_HELPER") == "1" {
		os.Exit(runHelper(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func runHelper(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "missing helper mode")
		return 2
	}
	switch args[0] {
	case "empty":
		return 0
	case "emit-file":
		data, err := os.ReadFile(args[1])
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		_, _ = os.Stdout.Write(data)
		return 0
	case "inspect-env-and-args":
		fmt.Printf(`{"id":"env","name":"env","metadata":{"proto":%q,"source_name":%q,"inherited":%q,"arg1":%q,"arg2":%q}}`+"\n",
			os.Getenv("CRUMB_PROTOCOL_VERSION"),
			os.Getenv("CRUMB_SOURCE_NAME"),
			os.Getenv("CRUMB_INHERITED_TEST"),
			args[1],
			args[2],
		)
		return 0
	case "fail-with-stderr":
		fmt.Fprintln(os.Stdout, `{"id":"partial","name":"partial"}`)
		fmt.Fprint(os.Stderr, args[1])
		return 7
	case "big-stderr":
		// Write > 64 KiB to stderr (70 KiB) and succeed with 1 entry.
		chunk := strings.Repeat("E", 70*1024)
		fmt.Fprint(os.Stderr, chunk)
		fmt.Fprintln(os.Stdout, `{"id":"ok","name":"ok"}`)
		return 0
	case "exact-1mib-line":
		// Write a single valid NDJSON line whose content is exact MaxLineBytes (1 MiB), followed by \n.
		prefix := `{"id":"exact1mib","name":"`
		suffix := `"}`
		pad := strings.Repeat("a", plugin.MaxLineBytes-len(prefix)-len(suffix))
		_, _ = os.Stdout.WriteString(prefix + pad + suffix + "\n")
		return 0
	case "over-1mib-line":
		// Write a single valid NDJSON line whose content is MaxLineBytes + 1 byte, followed by \n.
		prefix := `{"id":"over1mib","name":"`
		suffix := `"}`
		pad := strings.Repeat("a", plugin.MaxLineBytes+1-len(prefix)-len(suffix))
		_, _ = os.Stdout.WriteString(prefix + pad + suffix + "\n")
		return 0
	case "long-line":
		// Write a single line exceeding 1 MiB.
		line := `{"id":"x","name":"` + strings.Repeat("a", plugin.MaxLineBytes+100) + `"}` + "\n"
		_, _ = os.Stdout.WriteString(line)
		return 0
	case "exact-stdout":
		// Write exact MaxStdoutBytes using 512 KiB valid NDJSON lines (< 1 MiB line cap).
		// Each line is 524,288 bytes (512 KiB); 64 lines = exactly 32 MiB.
		const targetLineBytes = 512 * 1024
		prefix := `{"id":"item-%02d","name":"`
		suffix := `"}` + "\n"
		padLen := targetLineBytes - len(fmt.Sprintf(prefix, 0)) - len(suffix)
		pad := strings.Repeat("x", padLen)
		for i := range 64 {
			fmt.Printf(prefix+"%s"+suffix, i, pad)
		}
		return 0
	case "exceed-stdout":
		// Write > 32 MiB using 512 KiB valid NDJSON lines.
		const targetLineBytes = 512 * 1024
		prefix := `{"id":"item-%02d","name":"`
		suffix := `"}` + "\n"
		padLen := targetLineBytes - len(fmt.Sprintf(prefix, 0)) - len(suffix)
		pad := strings.Repeat("x", padLen)
		for i := range 66 {
			if _, err := fmt.Printf(prefix+"%s"+suffix, i, pad); err != nil {
				return 0
			}
		}
		return 0
	case "spawn-and-hang":
		exe, err := os.Executable()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		grand := exec.Command(exe, "sleep-forever")
		grand.Stdout = os.Stdout
		grand.Stderr = os.Stderr
		if err := grand.Start(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		pids := fmt.Sprintf("%d %d", os.Getpid(), grand.Process.Pid)
		if err := os.WriteFile(args[1], []byte(pids), 0o600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		time.Sleep(30 * time.Second)
		return 0
	case "sleep-forever":
		time.Sleep(30 * time.Second)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown mode: %s\n", args[0])
		return 2
	}
}

func TestPluginPathOnlyDefaultsEnrichmentAndEmptyExitZero(t *testing.T) {
	t.Setenv("CRUMB_TEST_PLUGIN_HELPER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("exit 0 empty stdout returns zero entries", func(t *testing.T) {
		src := plugin.New(plugin.Options{
			Name:    "cargo",
			Command: []string{exe, "empty"},
		})
		if src.Name() != "cargo" {
			t.Fatalf("Name() = %q, want %q", src.Name(), "cargo")
		}
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error: %v", err)
		}
		if len(entries) != 0 {
			t.Errorf("len(entries) = %d, want 0", len(entries))
		}
	})

	t.Run("path-only NDJSON skips blank lines, canonicalizes id, defaults name, enriches lstat/readlink, and stamps source", func(t *testing.T) {
		dir := t.TempDir()
		realDir := filepath.Join(dir, "real")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		aliasDir := filepath.Join(dir, "alias")
		if err := os.Symlink(realDir, aliasDir); err != nil {
			t.Fatal(err)
		}

		binPath := filepath.Join(realDir, "rg")
		if err := os.WriteFile(binPath, []byte("#!/bin/sh\necho rg\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		linkTarget := filepath.Join(realDir, "fd-real")
		if err := os.WriteFile(linkTarget, []byte("#!/bin/sh\necho fd\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(aliasDir, "fd")
		if err := os.Symlink(linkTarget, linkPath); err != nil {
			t.Fatal(err)
		}

		payloadFile := filepath.Join(dir, "out.ndjson")
		ndjson := fmt.Sprintf("\n   \n{\"path\": %q, \"source\": \"wrong\", \"metadata\": {\"crate\": \"ripgrep\"}}\n\t\n{\"path\": %q}\n",
			filepath.Join(aliasDir, "rg"), linkPath)
		if err := os.WriteFile(payloadFile, []byte(ndjson), 0o600); err != nil {
			t.Fatal(err)
		}

		src := plugin.New(plugin.Options{
			Name:    "cargo",
			Command: []string{exe, "emit-file", payloadFile},
		})
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("len(entries) = %d (%+v), want 2", len(entries), entries)
		}

		e0 := entries[0]
		if e0.Source != "cargo" {
			t.Errorf("e0.Source = %q, want %q", e0.Source, "cargo")
		}
		if e0.ID != binPath {
			t.Errorf("e0.ID = %q, want canonical %q", e0.ID, binPath)
		}
		if e0.Name != "rg" {
			t.Errorf("e0.Name = %q, want %q", e0.Name, "rg")
		}
		if e0.Mode.Perm() != 0o755 || !e0.Mode.IsRegular() {
			t.Errorf("e0.Mode = %v, want regular 0755", e0.Mode)
		}
		if e0.Size == nil || *e0.Size == 0 || e0.ModTime == nil || e0.Owner == "" || e0.Group == "" {
			t.Errorf("e0 missing lstat stats: %+v", e0)
		}
		if e0.Metadata["crate"] != "ripgrep" {
			t.Errorf("e0.Metadata = %v, want crate=ripgrep", e0.Metadata)
		}

		e1 := entries[1]
		wantLinkID := filepath.Join(realDir, "fd")
		if e1.Source != "cargo" {
			t.Errorf("e1.Source = %q, want %q", e1.Source, "cargo")
		}
		if e1.ID != wantLinkID {
			t.Errorf("e1.ID = %q, want canonical dir+base %q (must not chase leaf symlink)", e1.ID, wantLinkID)
		}
		if e1.Name != "fd" {
			t.Errorf("e1.Name = %q, want %q", e1.Name, "fd")
		}
		if e1.Mode&fs.ModeSymlink == 0 || e1.SymlinkTarget != linkTarget {
			t.Errorf("e1 symlink stats: mode=%v target=%q, want symlink -> %q", e1.Mode, e1.SymlinkTarget, linkTarget)
		}
	})
}

func TestPluginNonFilesystemDuplicateIDsAndLineNumberedErrors(t *testing.T) {
	t.Setenv("CRUMB_TEST_PLUGIN_HELPER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("non-filesystem entries preserve size and metadata and deduplicate duplicate IDs keeping first", func(t *testing.T) {
		payloadFile := filepath.Join(t.TempDir(), "apps.ndjson")
		ndjson := strings.Join([]string{
			`{"id": "pkg-a", "name": "Alpha", "size": 2048, "metadata": {"ver": "1.0"}}`,
			`{"id": "pkg-a", "name": "Alpha Duplicate", "size": 9999}`,
			`{"id": "pkg-b", "name": "Beta"}`,
		}, "\n") + "\n"
		if err := os.WriteFile(payloadFile, []byte(ndjson), 0o600); err != nil {
			t.Fatal(err)
		}

		src := plugin.New(plugin.Options{
			Name:    "brew",
			Command: []string{exe, "emit-file", payloadFile},
		})
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error: %v", err)
		}
		if len(entries) != 2 {
			t.Fatalf("len(entries) = %d (%+v), want 2", len(entries), entries)
		}
		if entries[0].Source != "brew" || entries[0].ID != "pkg-a" || entries[0].Name != "Alpha" {
			t.Errorf("entries[0] = %+v, want first pkg-a (Alpha)", entries[0])
		}
		if entries[0].Size == nil || *entries[0].Size != 2048 {
			t.Errorf("entries[0].Size = %v, want 2048", entries[0].Size)
		}
		if entries[0].Metadata["ver"] != "1.0" {
			t.Errorf("entries[0].Metadata = %v, want ver=1.0", entries[0].Metadata)
		}
		if entries[1].ID != "pkg-b" || entries[1].Name != "Beta" || entries[1].Path != "" {
			t.Errorf("entries[1] = %+v, want non-path pkg-b", entries[1])
		}
	})

	t.Run("malformed JSON and missing required fields report accurate 1-based line numbers", func(t *testing.T) {
		tests := []struct {
			name     string
			payload  string
			wantLine string
		}{
			{
				name:     "malformed JSON after blank line",
				payload:  "{\"id\":\"ok\",\"name\":\"ok\"}\n\n{not valid json}\n",
				wantLine: "line 3",
			},
			{
				name:     "missing id when path omitted",
				payload:  "{\"name\":\"no-id\"}\n",
				wantLine: "line 1",
			},
			{
				name:     "missing name when path omitted",
				payload:  "\n{\"id\":\"no-name\"}\n",
				wantLine: "line 2",
			},
			{
				name:     "non-object JSON null",
				payload:  "null\n",
				wantLine: "line 1",
			},
			{
				name:     "trailing JSON token on line",
				payload:  "{\"id\":\"a\",\"name\":\"a\"} {}\n",
				wantLine: "line 1",
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				payloadFile := filepath.Join(t.TempDir(), "bad.ndjson")
				if err := os.WriteFile(payloadFile, []byte(tc.payload), 0o600); err != nil {
					t.Fatal(err)
				}
				src := plugin.New(plugin.Options{
					Name:    "bad",
					Command: []string{exe, "emit-file", payloadFile},
				})
				_, err := src.Discover(t.Context())
				if err == nil {
					t.Fatalf("Discover() error = nil, want line-numbered error")
				}
				if !strings.Contains(err.Error(), tc.wantLine) {
					t.Errorf("err = %q, want %q", err.Error(), tc.wantLine)
				}
			})
		}
	})

	t.Run("direct argv execution without shell wrapping and env injection", func(t *testing.T) {
		t.Setenv("CRUMB_INHERITED_TEST", "hello-world")
		src := plugin.New(plugin.Options{
			Name:    "custom-src",
			Command: []string{exe, "inspect-env-and-args", "two words; $CRUMB_SOURCE_NAME", "$(echo nope)"},
		})
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error: %v", err)
		}
		if len(entries) != 1 {
			t.Fatalf("len(entries) = %d, want 1", len(entries))
		}
		meta := entries[0].Metadata
		if meta["proto"] != "1" {
			t.Errorf("CRUMB_PROTOCOL_VERSION = %q, want 1", meta["proto"])
		}
		if meta["source_name"] != "custom-src" {
			t.Errorf("CRUMB_SOURCE_NAME = %q, want custom-src", meta["source_name"])
		}
		if meta["inherited"] != "hello-world" {
			t.Errorf("CRUMB_INHERITED_TEST = %q, want hello-world", meta["inherited"])
		}
		if meta["arg1"] != "two words; $CRUMB_SOURCE_NAME" || meta["arg2"] != "$(echo nope)" {
			t.Errorf("args were shell-expanded or split: arg1=%q arg2=%q", meta["arg1"], meta["arg2"])
		}
	})

	t.Run("respects IgnorePath for path-backed entries", func(t *testing.T) {
		dir := t.TempDir()
		keep := filepath.Join(dir, "keep")
		skip := filepath.Join(dir, "skip")
		for _, p := range []string{keep, skip} {
			if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		payloadFile := filepath.Join(dir, "paths.ndjson")
		ndjson := fmt.Sprintf("{\"path\": %q}\n{\"path\": %q}\n", skip, keep)
		if err := os.WriteFile(payloadFile, []byte(ndjson), 0o600); err != nil {
			t.Fatal(err)
		}

		src := plugin.New(plugin.Options{
			Name:       "cargo",
			Command:    []string{exe, "emit-file", payloadFile},
			IgnorePath: func(p string) bool { return p == skip },
		})
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error: %v", err)
		}
		got := make([]string, len(entries))
		for i, e := range entries {
			got[i] = e.Path
		}
		if !slices.Equal(got, []string{keep}) {
			t.Errorf("entries paths = %v, want [%s]", got, keep)
		}
	})
}

func TestPluginErrorsStderrCapsStdoutCapsAndProcessGroupCleanup(t *testing.T) {
	t.Setenv("CRUMB_TEST_PLUGIN_HELPER", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}

	t.Run("missing executable returns error", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "does-not-exist")
		src := plugin.New(plugin.Options{
			Name:    "missing",
			Command: []string{missing},
		})
		_, err := src.Discover(t.Context())
		if err == nil {
			t.Fatalf("Discover() error = nil, want error for missing executable")
		}
	})

	t.Run("non-zero exit returns exit status and captured stderr", func(t *testing.T) {
		src := plugin.New(plugin.Options{
			Name:    "broken",
			Command: []string{exe, "fail-with-stderr", "something went wrong\n"},
		})
		entries, err := src.Discover(t.Context())
		if err == nil {
			t.Fatalf("Discover() error = nil, want exit status error")
		}
		if len(entries) != 0 {
			t.Errorf("entries = %+v, want none on non-zero exit", entries)
		}
		if !strings.Contains(err.Error(), "exit status 7") {
			t.Errorf("err = %q, want exit status 7", err.Error())
		}
		if !strings.Contains(err.Error(), "something went wrong") {
			t.Errorf("err = %q, want captured stderr", err.Error())
		}
	})

	t.Run("64 KiB stderr cap truncates cleanly and surfaces on verbose without failing", func(t *testing.T) {
		var verboseMsgs []string
		src := plugin.New(plugin.Options{
			Name:    "noisy",
			Command: []string{exe, "big-stderr"},
			Verbose: func(msg string) {
				verboseMsgs = append(verboseMsgs, msg)
			},
		})
		entries, err := src.Discover(t.Context())
		if err != nil {
			t.Fatalf("Discover() error: %v", err)
		}
		if len(entries) != 1 || entries[0].ID != "ok" {
			t.Fatalf("entries = %+v, want [ok]", entries)
		}
		if len(verboseMsgs) != 1 {
			t.Fatalf("len(verboseMsgs) = %d, want 1", len(verboseMsgs))
		}
		msg := verboseMsgs[0]
		if !strings.HasSuffix(msg, "... (truncated)") {
			t.Errorf("verbose stderr does not end with '... (truncated)': tail=%q", msg[max(0, len(msg)-40):])
		}
		// Verbose message prefix is "<name>: stderr: " + <= 64 KiB capped stderr.
		if len(msg) > plugin.MaxStderrBytes+len("noisy: stderr: ") {
			t.Errorf("verbose stderr length = %d, exceeds 64 KiB cap + prefix", len(msg))
		}
	})

	t.Run("1 MiB max line length allows exact 1 MiB and fails on 1 MiB + 1 byte with line-numbered error", func(t *testing.T) {
		exactSrc := plugin.New(plugin.Options{
			Name:    "exactline",
			Command: []string{exe, "exact-1mib-line"},
		})
		entries, err := exactSrc.Discover(t.Context())
		if err != nil {
			t.Fatalf("exact 1 MiB line Discover() error: %v", err)
		}
		if len(entries) != 1 || entries[0].ID != "exact1mib" {
			t.Fatalf("exact 1 MiB entries = %+v, want [exact1mib]", entries)
		}

		overSrc := plugin.New(plugin.Options{
			Name:    "overline",
			Command: []string{exe, "over-1mib-line"},
		})
		_, err = overSrc.Discover(t.Context())
		if err == nil {
			t.Fatalf("over 1 MiB Discover() error = nil, want 1 MiB line limit error")
		}
		if !strings.Contains(err.Error(), "line 1") || !strings.Contains(err.Error(), "1 MiB") {
			t.Errorf("err = %q, want line 1 1 MiB error", err.Error())
		}

		src := plugin.New(plugin.Options{
			Name:    "longline",
			Command: []string{exe, "long-line"},
		})
		_, err = src.Discover(t.Context())
		if err == nil {
			t.Fatalf("Discover() error = nil, want 1 MiB line limit error")
		}
		if !strings.Contains(err.Error(), "line 1") || !strings.Contains(err.Error(), "1 MiB") {
			t.Errorf("err = %q, want line 1 1 MiB error", err.Error())
		}
	})

	t.Run("32 MiB stdout cap allows exact 32 MiB and rejects > 32 MiB", func(t *testing.T) {
		okSrc := plugin.New(plugin.Options{
			Name:    "exact32",
			Command: []string{exe, "exact-stdout"},
			Timeout: 10 * time.Second,
		})
		entries, err := okSrc.Discover(t.Context())
		if err != nil {
			t.Fatalf("exact 32 MiB Discover() error: %v", err)
		}
		if len(entries) == 0 {
			t.Fatalf("expected entries from exact 32 MiB output")
		}

		overSrc := plugin.New(plugin.Options{
			Name:    "over32",
			Command: []string{exe, "exceed-stdout"},
			Timeout: 10 * time.Second,
		})
		_, err = overSrc.Discover(t.Context())
		if err == nil {
			t.Fatalf("over 32 MiB Discover() error = nil, want 32 MiB limit error")
		}
		if !strings.Contains(err.Error(), "32 MiB") {
			t.Errorf("err = %q, want 32 MiB limit error", err.Error())
		}
	})

	t.Run("timeout kills entire process group including grandchildren", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "pids")
		src := plugin.New(plugin.Options{
			Name:    "hang",
			Command: []string{exe, "spawn-and-hang", pidFile},
			Timeout: 250 * time.Millisecond,
		})
		start := time.Now()
		_, err := src.Discover(t.Context())
		elapsed := time.Since(start)
		if err == nil {
			t.Fatalf("Discover() error = nil, want timeout error")
		}
		if !strings.Contains(err.Error(), "timed out") {
			t.Errorf("err = %q, want timeout error", err.Error())
		}
		if elapsed > 3*time.Second {
			t.Errorf("Discover() took %s, expected prompt pgid kill", elapsed)
		}

		raw, readErr := os.ReadFile(pidFile)
		if readErr != nil {
			t.Fatalf("read pidFile: %v", readErr)
		}
		fields := strings.Fields(string(raw))
		if len(fields) != 2 {
			t.Fatalf("pidFile = %q, want 2 pids", string(raw))
		}
		for _, field := range fields {
			pid, convErr := strconv.Atoi(field)
			if convErr != nil {
				t.Fatalf("parse pid %q: %v", field, convErr)
			}
			deadline := time.Now().Add(2 * time.Second)
			for {
				killErr := syscall.Kill(pid, 0)
				if errors.Is(killErr, syscall.ESRCH) {
					break
				}
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("process %d survived process-group timeout kill", pid)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	})

	t.Run("context cancellation returns ctx.Err and kills process group", func(t *testing.T) {
		pidFile := filepath.Join(t.TempDir(), "cancel-pids")
		ctx, cancel := context.WithCancelCause(t.Context())
		sentinel := errors.New("canceled by test")
		go func() {
			time.Sleep(150 * time.Millisecond)
			cancel(sentinel)
		}()

		src := plugin.New(plugin.Options{
			Name:    "hang-cancel",
			Command: []string{exe, "spawn-and-hang", pidFile},
			Timeout: 10 * time.Second,
		})
		_, err := src.Discover(ctx)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Discover() err = %v, want context.Canceled", err)
		}

		raw, readErr := os.ReadFile(pidFile)
		if readErr != nil {
			t.Fatalf("read pidFile: %v", readErr)
		}
		for _, field := range strings.Fields(string(raw)) {
			pid, _ := strconv.Atoi(field)
			deadline := time.Now().Add(2 * time.Second)
			for {
				if errors.Is(syscall.Kill(pid, 0), syscall.ESRCH) {
					break
				}
				if time.Now().After(deadline) {
					_ = syscall.Kill(pid, syscall.SIGKILL)
					t.Fatalf("process %d survived context cancellation", pid)
				}
				time.Sleep(20 * time.Millisecond)
			}
		}
	})
}
