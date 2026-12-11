package source

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"
)

// Subprocess resource bounds from Spec Section 4.3 and Section 8.4.
const (
	DefaultCommandTimeout = 10 * time.Second
	MaxStdoutBytes        = 32 * 1024 * 1024
	MaxStdoutLineBytes    = 1 * 1024 * 1024
	MaxStderrBytes        = 64 * 1024

	truncatedSuffix = "... (truncated)"
)

var (
	// ErrStdoutLimit indicates a subprocess exceeded the 32 MiB stdout byte cap.
	ErrStdoutLimit = errors.New("stdout exceeded 32 MiB limit")
	// ErrStdoutLineLimit indicates a subprocess emitted a single line exceeding 1 MiB.
	ErrStdoutLineLimit = errors.New("stdout line exceeded 1 MiB limit")
)

// CommandOptions configures bounded subprocess execution with process-group cleanup.
type CommandOptions struct {
	Binary   string
	Args     []string
	Env      []string
	Timeout  time.Duration
	OnLine   func(line string) error
	OnStderr func(stderr string)
}

// RunCommand executes opts.Binary directly (without a shell) in its own Linux process
// group, streams stdout lines up to 1 MiB/line and 32 MiB total, captures up to 64 KiB
// of stderr diagnostics, and kills the entire process group (-pgid) on timeout,
// cancellation, stdout-limit violation, or OnLine failure.
func RunCommand(ctx context.Context, opts CommandOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = DefaultCommandTimeout
	}

	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, opts.Binary, opts.Args...)
	if len(opts.Env) > 0 {
		cmd.Env = opts.Env
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		return killProcessGroup(cmd)
	}
	cmd.WaitDelay = 250 * time.Millisecond

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("create stdout pipe: %w", err)
	}
	var stderrBuf cappedBuffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		return err
	}

	readErr := scanBoundedLines(stdoutPipe, opts.OnLine)
	if readErr != nil {
		// Kill -pgid immediately when a limit or line callback fails.
		cancel()
	}

	waitErr := cmd.Wait()
	if opts.OnStderr != nil {
		if msg := strings.TrimSpace(stderrBuf.String()); msg != "" {
			opts.OnStderr(msg)
		}
	}

	if err := ctx.Err(); err != nil {
		return err
	}
	if errors.Is(cmdCtx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("command timed out after %s: %w", timeout, context.DeadlineExceeded)
	}
	if readErr != nil {
		return readErr
	}
	if waitErr != nil {
		if msg := strings.TrimSpace(stderrBuf.String()); msg != "" {
			return fmt.Errorf("%w: %s", waitErr, msg)
		}
		return waitErr
	}
	return nil
}

func scanBoundedLines(r io.Reader, onLine func(string) error) error {
	lr := &stdoutLimitReader{r: r, remaining: MaxStdoutBytes}
	scanner := bufio.NewScanner(lr)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, MaxStdoutLineBytes+1)

	for scanner.Scan() {
		if len(scanner.Bytes()) > MaxStdoutLineBytes {
			return ErrStdoutLineLimit
		}
		if onLine == nil {
			continue
		}
		if err := onLine(scanner.Text()); err != nil {
			return err
		}
	}
	if err := scanner.Err(); err != nil {
		if errors.Is(err, bufio.ErrTooLong) {
			return ErrStdoutLineLimit
		}
		return err
	}
	return nil
}

func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	if errors.Is(err, syscall.ESRCH) {
		return nil
	}
	return err
}

type stdoutLimitReader struct {
	r         io.Reader
	remaining int64
}

func (l *stdoutLimitReader) Read(p []byte) (int, error) {
	if l.remaining <= 0 {
		var one [1]byte
		n, err := l.r.Read(one[:])
		if n > 0 {
			return 0, ErrStdoutLimit
		}
		return 0, err
	}
	if int64(len(p)) > l.remaining {
		p = p[:l.remaining]
	}
	n, err := l.r.Read(p)
	l.remaining -= int64(n)
	return n, err
}

type cappedBuffer struct {
	buf       []byte
	truncated bool
}

func (b *cappedBuffer) Write(p []byte) (int, error) {
	if len(b.buf) < MaxStderrBytes {
		avail := MaxStderrBytes - len(b.buf)
		if len(p) <= avail {
			b.buf = append(b.buf, p...)
		} else {
			b.buf = append(b.buf, p[:avail]...)
			b.truncated = true
		}
	} else if len(p) > 0 {
		b.truncated = true
	}
	return len(p), nil
}

func (b *cappedBuffer) String() string {
	if !b.truncated {
		return string(b.buf)
	}
	limit := max(0, MaxStderrBytes-len(truncatedSuffix))
	kept := b.buf
	if len(kept) > limit {
		kept = kept[:limit]
	}
	// Avoid splitting a trailing multi-byte UTF-8 rune at the truncation boundary.
	for n := 1; n <= 3 && n <= len(kept); n++ {
		tail := kept[len(kept)-n:]
		if utf8.RuneStart(tail[0]) {
			if !utf8.FullRune(tail) {
				kept = kept[:len(kept)-n]
			}
			break
		}
	}
	return string(kept) + truncatedSuffix
}
