// Package filter implements Exempt Path and Exempt Source rules.
package filter

import (
	"cmp"
	"errors"
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/adystag/crumb/internal/source"
)

// Options configures Exempt Path and Exempt Source rules.
type Options struct {
	ConfigExemptPaths []string
	CLIExemptPaths    []string
	ExemptSources     []string
	HomeDir           string
	WorkingDir        string
}

// Matcher evaluates Exempt Path and Exempt Source rules.
// Its methods are safe for concurrent use by multiple goroutines.
type Matcher struct {
	exemptPaths   []string
	exemptSources map[string]struct{}
}

// New validates, normalizes, and compiles Exempt Path and Exempt Source rules into a Matcher.
func New(opts Options) (*Matcher, error) {
	cfgExempt, err := normalizeLayer(opts.ConfigExemptPaths, false, opts.HomeDir, opts.WorkingDir)
	if err != nil {
		return nil, fmt.Errorf("config exempt_paths: %w", err)
	}
	cliExempt, err := normalizeLayer(opts.CLIExemptPaths, true, opts.HomeDir, opts.WorkingDir)
	if err != nil {
		return nil, fmt.Errorf("CLI --exempt-path: %w", err)
	}

	seen := make(map[string]struct{}, len(cfgExempt)+len(cliExempt))
	exemptPaths := make([]string, 0, len(cfgExempt)+len(cliExempt))
	for _, p := range cfgExempt {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		exemptPaths = append(exemptPaths, p)
	}
	for _, p := range cliExempt {
		if _, ok := seen[p]; ok {
			continue
		}
		seen[p] = struct{}{}
		exemptPaths = append(exemptPaths, p)
	}
	slices.SortFunc(exemptPaths, func(a, b string) int {
		if c := cmp.Compare(len(b), len(a)); c != 0 {
			return c
		}
		return cmp.Compare(a, b)
	})

	exemptSources := make(map[string]struct{}, len(opts.ExemptSources))
	for _, s := range opts.ExemptSources {
		if s != "" {
			exemptSources[s] = struct{}{}
		}
	}

	return &Matcher{
		exemptPaths:   exemptPaths,
		exemptSources: exemptSources,
	}, nil
}

// IsExemptPath reports whether path matches an Exempt Path rule.
func (m *Matcher) IsExemptPath(path string) bool {
	if m == nil || path == "" || !filepath.IsAbs(path) {
		return false
	}
	canon := canonicalizeCandidate(path)
	for _, p := range m.exemptPaths {
		if source.HasSegmentPrefix(canon, p) {
			return true
		}
	}
	return false
}

// IsExemptSource reports whether source is listed as an Exempt Source.
func (m *Matcher) IsExemptSource(source string) bool {
	if m == nil || source == "" {
		return false
	}
	_, ok := m.exemptSources[source]
	return ok
}

// IsExempt reports whether an Entry with (source, path) is exempt from Baseline suppression.
func (m *Matcher) IsExempt(source, path string) bool {
	if m == nil {
		return false
	}
	if m.IsExemptSource(source) {
		return true
	}
	return m.IsExemptPath(path)
}

func normalizeLayer(paths []string, allowRelative bool, homeDir, workingDir string) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, raw := range paths {
		norm, err := normalizeRulePath(raw, allowRelative, homeDir, workingDir)
		if err != nil {
			return nil, err
		}
		if _, ok := seen[norm]; ok {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	return out, nil
}

func normalizeRulePath(raw string, allowRelative bool, homeDir, workingDir string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", errors.New("path rule must not be empty")
	}

	p := raw
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := resolveHomeDir(homeDir)
		if err != nil {
			return "", fmt.Errorf("expand home directory in %q: %w", raw, err)
		}
		if p == "~" {
			p = home
		} else {
			p = filepath.Join(home, p[2:])
		}
	}

	if !filepath.IsAbs(p) {
		if !allowRelative {
			return "", fmt.Errorf("relative path %q is not allowed in config (must be absolute or start with ~/)", raw)
		}
		cwd := strings.TrimSpace(workingDir)
		if cwd == "" {
			var err error
			cwd, err = os.Getwd()
			if err != nil {
				return "", fmt.Errorf("resolve working directory for %q: %w", raw, err)
			}
		}
		p = filepath.Join(cwd, p)
	}

	return canonicalizeCandidate(filepath.Clean(p)), nil
}

// canonicalizeCandidate canonicalizes existing directory aliases along absPath
// without chasing a non-directory leaf symlink (such as an individual binary symlink).
func canonicalizeCandidate(absPath string) string {
	clean := filepath.Clean(absPath)

	if info, err := os.Stat(clean); err == nil && info.IsDir() {
		if resolved, err := filepath.EvalSymlinks(clean); err == nil {
			return filepath.Clean(resolved)
		}
		return clean
	}

	tail := []string{filepath.Base(clean)}
	cur := filepath.Dir(clean)

	for cur != "/" && cur != "." {
		info, err := os.Stat(cur)
		if err == nil {
			if info.IsDir() {
				if resolved, err := filepath.EvalSymlinks(cur); err == nil {
					parts := make([]string, 0, len(tail)+1)
					parts = append(parts, filepath.Clean(resolved))
					for i := len(tail) - 1; i >= 0; i-- {
						parts = append(parts, tail[i])
					}
					return filepath.Join(parts...)
				}
			}
			return clean
		}
		if errors.Is(err, syscall.ENOTDIR) {
			return clean
		}
		if !errors.Is(err, os.ErrNotExist) {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = filepath.Dir(cur)
	}

	if cur == "/" {
		if resolved, err := filepath.EvalSymlinks("/"); err == nil {
			parts := make([]string, 0, len(tail)+1)
			parts = append(parts, filepath.Clean(resolved))
			for i := len(tail) - 1; i >= 0; i-- {
				parts = append(parts, tail[i])
			}
			return filepath.Join(parts...)
		}
	}

	return clean
}

func resolveHomeDir(override string) (string, error) {
	if strings.TrimSpace(override) != "" {
		return filepath.Clean(override), nil
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return home, nil
	}
	u, err := user.Current()
	if err != nil {
		return "", err
	}
	if u.HomeDir == "" {
		return "", errors.New("home directory is empty")
	}
	return u.HomeDir, nil
}
