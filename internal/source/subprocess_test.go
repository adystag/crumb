package source_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/source"
)

func TestRunCommandStreamsLinesAndCapturesStderrOnFailure(t *testing.T) {
	t.Run("streams lines on success", func(t *testing.T) {
		script := filepath.Join(t.TempDir(), "ok.sh")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nprintf 'alpha\nbeta\n'\n"), 0o755); err != nil {
			t.Fatal(err)
		}

		var lines []string
		err := source.RunCommand(t.Context(), source.CommandOptions{
			Binary: script,
			OnLine: func(line string) error {
				lines = append(lines, line)
				return nil
			},
		})
		if err != nil {
			t.Fatalf("RunCommand() unexpected error: %v", err)
		}
		if len(lines) != 2 || lines[0] != "alpha" || lines[1] != "beta" {
			t.Errorf("lines = %q, want [alpha beta]", lines)
		}
	})

	t.Run("non-zero exit includes truncated stderr", func(t *testing.T) {
		script := filepath.Join(t.TempDir(), "fail.sh")
		// Emit > 64 KiB on stderr to verify draining + truncation.
		body := "#!/bin/sh\ndd if=/dev/zero bs=1024 count=70 2>/dev/null | tr '\\0' 'e' >&2\nexit 3\n"
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}

		err := source.RunCommand(t.Context(), source.CommandOptions{
			Binary:  script,
			Timeout: 5 * time.Second,
		})
		if err == nil {
			t.Fatal("RunCommand() error = nil, want non-zero exit error")
		}
		if !strings.Contains(err.Error(), "... (truncated)") {
			t.Errorf("error = %q, want truncated stderr marker", err.Error())
		}
		if len(err.Error()) > source.MaxStderrBytes+256 {
			t.Errorf("error length = %d, expected bounded near MaxStderrBytes (%d)", len(err.Error()), source.MaxStderrBytes)
		}
	})
}

func TestRunCommandKillsProcessGroupOnTimeout(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	script := filepath.Join(dir, "hang.sh")
	body := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho $! > %q\nwait\n", pidFile)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	err := source.RunCommand(t.Context(), source.CommandOptions{
		Binary:  script,
		Timeout: 150 * time.Millisecond,
	})
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("RunCommand() error = %v, want context.DeadlineExceeded", err)
	}

	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read child pid file: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if convErr != nil {
		t.Fatalf("parse child pid %q: %v", string(raw), convErr)
	}

	// Verify the grandchild in the process group was killed promptly.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if sigErr := syscall.Kill(pid, 0); errors.Is(sigErr, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("grandchild pid %d survived process-group kill after timeout", pid)
}

func TestRunCommandKillsProcessGroupOnContextCancel(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "child.pid")
	readyFile := filepath.Join(dir, "ready")
	script := filepath.Join(dir, "wait.sh")
	body := fmt.Sprintf("#!/bin/sh\nsleep 30 &\necho $! > %q\ntouch %q\nwait\n", pidFile, readyFile)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- source.RunCommand(ctx, source.CommandOptions{
			Binary:  script,
			Timeout: 5 * time.Second,
		})
	}()

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(readyFile); err == nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()

	err := <-done
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RunCommand() error = %v, want context.Canceled", err)
	}

	raw, readErr := os.ReadFile(pidFile)
	if readErr != nil {
		t.Fatalf("read child pid file: %v", readErr)
	}
	pid, convErr := strconv.Atoi(strings.TrimSpace(string(raw)))
	if convErr != nil {
		t.Fatalf("parse child pid %q: %v", string(raw), convErr)
	}

	killDeadline := time.Now().Add(time.Second)
	for time.Now().Before(killDeadline) {
		if sigErr := syscall.Kill(pid, 0); errors.Is(sigErr, syscall.ESRCH) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	t.Fatalf("grandchild pid %d survived process-group kill after cancel", pid)
}

func TestRunCommandEnforcesStdoutLineAndTotalCaps(t *testing.T) {
	t.Run("1 MiB line limit", func(t *testing.T) {
		dir := t.TempDir()
		script := filepath.Join(dir, "longline.sh")
		// Write > 1 MiB on a single line without newline.
		body := "#!/bin/sh\ndd if=/dev/zero bs=1024 count=1030 2>/dev/null | tr '\\0' 'a'\n"
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}

		err := source.RunCommand(t.Context(), source.CommandOptions{
			Binary:  script,
			Timeout: 5 * time.Second,
		})
		if !errors.Is(err, source.ErrStdoutLineLimit) {
			t.Fatalf("RunCommand() error = %v, want ErrStdoutLineLimit", err)
		}
	})

	t.Run("32 MiB total stdout limit", func(t *testing.T) {
		dir := t.TempDir()
		script := filepath.Join(dir, "bigstdout.sh")
		// Emit ~33 MiB of short lines.
		chunk := strings.Repeat("x", 1023) + "\n"
		dataFile := filepath.Join(dir, "chunk.txt")
		if err := os.WriteFile(dataFile, bytes.Repeat([]byte(chunk), 64), 0o600); err != nil {
			t.Fatal(err)
		}
		// 64 KiB * 530 = ~33.1 MiB
		body := fmt.Sprintf("#!/bin/sh\ni=0\nwhile [ \"$i\" -lt 530 ]; do\n  cat %q\n  i=$((i + 1))\ndone\n", dataFile)
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}

		err := source.RunCommand(t.Context(), source.CommandOptions{
			Binary:  script,
			Timeout: 10 * time.Second,
		})
		if !errors.Is(err, source.ErrStdoutLimit) {
			t.Fatalf("RunCommand() error = %v, want ErrStdoutLimit", err)
		}
	})
}
