// Package plugin implements Crumb's runtime NDJSON Source plugin adapter.
package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

const (
	// DefaultTimeout is the default subprocess execution timeout per plugin run.
	DefaultTimeout = source.DefaultCommandTimeout
	// MaxStdoutBytes caps total stdout read from a plugin subprocess (32 MiB).
	MaxStdoutBytes = source.MaxStdoutBytes
	// MaxLineBytes caps a single NDJSON line length on stdout (1 MiB).
	MaxLineBytes = source.MaxStdoutLineBytes
	// MaxStderrBytes caps captured stderr diagnostics from a plugin subprocess (64 KiB).
	MaxStderrBytes = source.MaxStderrBytes
)

// Options configures a runtime NDJSON plugin Source.
type Options struct {
	Name       string
	Command    []string
	Timeout    time.Duration
	Env        []string
	IgnorePath func(path string) bool
	Enricher   *source.Enricher
	Warn       func(msg string)
	Verbose    func(msg string)
}

// Source executes an external command plugin and parses its NDJSON stdout into Entries.
type Source struct {
	opts Options
}

var _ source.Source = (*Source)(nil)

// New constructs a runtime plugin Source with the given options.
func New(opts Options) *Source {
	if opts.Timeout <= 0 {
		opts.Timeout = DefaultTimeout
	}
	return &Source{opts: opts}
}

// Name returns the configured plugin Source name.
func (s *Source) Name() string {
	return s.opts.Name
}

type ndjsonLine struct {
	ID       string            `json:"id"`
	Name     string            `json:"name"`
	Path     string            `json:"path"`
	Size     *int64            `json:"size"`
	Metadata map[string]string `json:"metadata"`
}

// Discover runs the configured plugin subprocess and parses its NDJSON output.
func (s *Source) Discover(ctx context.Context) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(s.opts.Name) == "" {
		return nil, errors.New("plugin name must not be empty")
	}
	if len(s.opts.Command) == 0 || strings.TrimSpace(s.opts.Command[0]) == "" {
		return nil, errors.New("plugin command must not be empty")
	}

	timeout := s.opts.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}

	baseEnv := s.opts.Env
	if baseEnv == nil {
		baseEnv = os.Environ()
	}

	enricher := s.opts.Enricher
	if enricher == nil {
		enricher = &source.Enricher{}
	}

	var entries []model.Entry
	seenIDs := make(map[string]struct{})
	lineNum := 0
	parseFailed := false
	var stderrOut string

	err := source.RunCommand(ctx, source.CommandOptions{
		Binary:  s.opts.Command[0],
		Args:    s.opts.Command[1:],
		Env:     buildPluginEnv(baseEnv, s.opts.Name),
		Timeout: timeout,
		OnLine: func(line string) error {
			lineNum++
			trimmed := bytes.TrimSpace([]byte(line))
			if len(trimmed) == 0 {
				return nil
			}
			entry, include, parseErr := s.parseLine(lineNum, trimmed, enricher)
			if parseErr != nil {
				parseFailed = true
				return parseErr
			}
			if _, dup := seenIDs[entry.ID]; dup {
				return nil
			}
			seenIDs[entry.ID] = struct{}{}
			if include {
				entries = append(entries, entry)
			}
			return nil
		},
		OnStderr: func(msg string) {
			stderrOut = msg
		},
	})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, source.ErrStdoutLineLimit) {
			return nil, formatPluginErr(fmt.Sprintf("line %d: %v", lineNum+1, err), stderrOut)
		}
		if parseFailed || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, source.ErrStdoutLimit) {
			return nil, formatPluginErr(err.Error(), stderrOut)
		}
		return nil, err
	}

	if stderrOut != "" && s.opts.Verbose != nil {
		s.opts.Verbose(fmt.Sprintf("%s: stderr: %s", s.opts.Name, stderrOut))
	}

	return entries, nil
}

func (s *Source) parseLine(lineNum int, trimmed []byte, enricher *source.Enricher) (model.Entry, bool, error) {
	if trimmed[0] != '{' {
		return model.Entry{}, false, fmt.Errorf("line %d: expected JSON object", lineNum)
	}

	var raw ndjsonLine
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return model.Entry{}, false, fmt.Errorf("line %d: malformed JSON: %w", lineNum, err)
	}

	hasPath := strings.TrimSpace(raw.Path) != ""
	var entry model.Entry
	entry.Source = s.opts.Name
	entry.Size = raw.Size
	if len(raw.Metadata) > 0 {
		entry.Metadata = raw.Metadata
	}

	if hasPath {
		cleanPath := filepath.Clean(raw.Path)
		entry.Path = cleanPath
		entry.ID = raw.ID
		if strings.TrimSpace(entry.ID) == "" {
			entry.ID = source.CanonicalEntryPath(entry)
		}
		entry.Name = raw.Name
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = filepath.Base(cleanPath)
		}
		if s.opts.IgnorePath != nil && s.opts.IgnorePath(entry.Path) {
			return entry, false, nil
		}
		if err := enricher.Enrich(&entry); err != nil {
			if errors.Is(err, fs.ErrPermission) && s.opts.Warn != nil {
				s.opts.Warn(fmt.Sprintf("crumb: warning: %s: %v", entry.Path, err))
			}
		}
	} else {
		if strings.TrimSpace(raw.ID) == "" {
			return model.Entry{}, false, fmt.Errorf("line %d: missing required field \"id\" when \"path\" is omitted", lineNum)
		}
		if strings.TrimSpace(raw.Name) == "" {
			return model.Entry{}, false, fmt.Errorf("line %d: missing required field \"name\" when \"path\" is omitted", lineNum)
		}
		entry.ID = raw.ID
		entry.Name = raw.Name
	}

	return entry, true, nil
}

func formatPluginErr(msg, stderrOut string) error {
	trimmed := strings.TrimSpace(stderrOut)
	if trimmed == "" {
		return errors.New(msg)
	}
	return fmt.Errorf("%s (stderr: %s)", msg, trimmed)
}

func buildPluginEnv(base []string, name string) []string {
	env := make([]string, 0, len(base)+2)
	for _, kv := range base {
		if strings.HasPrefix(kv, "CRUMB_PROTOCOL_VERSION=") || strings.HasPrefix(kv, "CRUMB_SOURCE_NAME=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "CRUMB_PROTOCOL_VERSION=1", "CRUMB_SOURCE_NAME="+name)
	return env
}
