// Package filter implements Exempt Path, Ignored Path, and Source-level filtering rules.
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

// ErrConflict indicates an exact path appears in both exempt and ignored rules within the same layer.
var ErrConflict = errors.New("conflicting exempt and ignored path")

type ruleKind uint8

const (
	ruleNone ruleKind = iota
	ruleExempt
	ruleIgnored
)

type rule struct {
	path string
	kind ruleKind
}

// Options configures Exempt Path, Ignored Path, and Exempt Source rules.
type Options struct {
	ConfigExemptPaths  []string
	ConfigIgnoredPaths []string
	CLIExemptPaths     []string
	CLIIgnoredPaths    []string
	ExemptSources      []string
	HomeDir            string
	WorkingDir         string
}

// Matcher evaluates path and Source filter rules.
// Its methods are safe for concurrent use by multiple goroutines.
type Matcher struct {
	rules         []rule
	exemptSources map[string]struct{}
}

// New validates, normalizes, and compiles path and Source rules into a Matcher.
func New(opts Options) (*Matcher, error) {
	cfgExempt, err := normalizeLayer(opts.ConfigExemptPaths, false, opts.HomeDir, opts.WorkingDir)
	if err != nil {
		return nil, fmt.Errorf("config exempt_paths: %w", err)
	}
	cfgIgnored, err := normalizeLayer(opts.ConfigIgnoredPaths, false, opts.HomeDir, opts.WorkingDir)
	if err != nil {
		return nil, fmt.Errorf("config ignored_paths: %w", err)
	}
	if err := checkLayerConflict("config", cfgExempt, cfgIgnored); err != nil {
		return nil, err
	}

	cliExempt, err := normalizeLayer(opts.CLIExemptPaths, true, opts.HomeDir, opts.WorkingDir)
	if err != nil {
		return nil, fmt.Errorf("CLI --exempt-path: %w", err)
	}
	cliIgnored, err := normalizeLayer(opts.CLIIgnoredPaths, true, opts.HomeDir, opts.WorkingDir)
	if err != nil {
		return nil, fmt.Errorf("CLI --ignore-path: %w", err)
	}
	if err := checkLayerConflict("cli", cliExempt, cliIgnored); err != nil {
		return nil, err
	}

	byPath := make(map[string]ruleKind, len(cfgExempt)+len(cfgIgnored)+len(cliExempt)+len(cliIgnored))
	for _, p := range cfgExempt {
		byPath[p] = ruleExempt
	}
	for _, p := range cfgIgnored {
		byPath[p] = ruleIgnored
	}
	// CLI flags override config rules on the exact same canonical path.
	for _, p := range cliExempt {
		byPath[p] = ruleExempt
	}
	for _, p := range cliIgnored {
		byPath[p] = ruleIgnored
	}

	rules := make([]rule, 0, len(byPath))
	for p, k := range byPath {
		rules = append(rules, rule{path: p, kind: k})
	}
	// Sort longest path first so the first segment-prefix match is the most specific rule.
	slices.SortFunc(rules, func(a, b rule) int {
		if c := cmp.Compare(len(b.path), len(a.path)); c != 0 {
			return c
		}
		return cmp.Compare(a.path, b.path)
	})

	exemptSources := make(map[string]struct{}, len(opts.ExemptSources))
	for _, s := range opts.ExemptSources {
		if s != "" {
			exemptSources[s] = struct{}{}
		}
	}

	return &Matcher{
		rules:         rules,
		exemptSources: exemptSources,
	}, nil
}

// IsIgnored reports whether path matches an Ignored Path rule after precedence resolution.
func (m *Matcher) IsIgnored(path string) bool {
	if m == nil || path == "" {
		return false
	}
	matched, ok := m.matchPath(path)
	return ok && matched.kind == ruleIgnored
}

// IsExemptPath reports whether path matches an Exempt Path rule after precedence resolution.
func (m *Matcher) IsExemptPath(path string) bool {
	if m == nil || path == "" {
		return false
	}
	matched, ok := m.matchPath(path)
	return ok && matched.kind == ruleExempt
}

// IsExemptSource reports whether source is listed in exempt_sources.
func (m *Matcher) IsExemptSource(source string) bool {
	if m == nil || source == "" {
		return false
	}
	_, ok := m.exemptSources[source]
	return ok
}

// IsExempt reports whether an Entry with (source, path) is exempt from Baseline suppression.
// Any matching Ignored Path overrides both Exempt Path and Exempt Source.
func (m *Matcher) IsExempt(source, path string) bool {
	if m == nil {
		return false
	}
	if path != "" {
		matched, ok := m.matchPath(path)
		if ok {
			return matched.kind == ruleExempt
		}
	}
	return m.IsExemptSource(source)
}

// ShouldSkipDir reports whether a directory can be skipped completely during scanning.
// It returns true when dir is ignored and no Exempt Path rule is nested underneath dir.
func (m *Matcher) ShouldSkipDir(dir string) bool {
	if m == nil || dir == "" {
		return false
	}
	canon := canonicalizeCandidate(dir)
	matched, ok := m.matchCanonical(canon)
	if !ok || matched.kind != ruleIgnored {
		return false
	}
	for _, r := range m.rules {
		if r.kind == ruleExempt && len(r.path) > len(canon) && source.HasSegmentPrefix(r.path, canon) {
			return false
		}
	}
	return true
}

func (m *Matcher) matchPath(path string) (rule, bool) {
	if !filepath.IsAbs(path) {
		return rule{}, false
	}
	return m.matchCanonical(canonicalizeCandidate(path))
}

func (m *Matcher) matchCanonical(canon string) (rule, bool) {
	for _, r := range m.rules {
		if source.HasSegmentPrefix(canon, r.path) {
			return r, true
		}
	}
	return rule{}, false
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

func checkLayerConflict(layer string, exempt, ignored []string) error {
	if len(exempt) == 0 || len(ignored) == 0 {
		return nil
	}
	ignSet := make(map[string]struct{}, len(ignored))
	for _, p := range ignored {
		ignSet[p] = struct{}{}
	}
	for _, p := range exempt {
		if _, ok := ignSet[p]; ok {
			return fmt.Errorf("%w in %s layer: %s", ErrConflict, layer, p)
		}
	}
	return nil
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
