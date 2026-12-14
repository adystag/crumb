// Package nvm implements the built-in nvm Source for Crumb.
package nvm

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

const sourceName = "nvm"

// Options configures an nvm Source.
type Options struct {
	NVMDir        string
	XDGConfigHome string
	HomeDir       string
	Enricher      *source.Enricher
	Warn          func(msg string)
	Verbose       func(msg string)
}

// Source discovers installed Node.js runtime versions under nvm's modern layout
// without invoking the nvm shell function.
type Source struct {
	opts Options
}

var _ source.Source = (*Source)(nil)

// New constructs an nvm Source with the given options.
func New(opts Options) *Source {
	return &Source{opts: opts}
}

// Name returns "nvm".
func (s *Source) Name() string {
	return sourceName
}

// RootDir returns the absolute canonical $NVM_DIR path when an nvm root exists.
func (s *Source) RootDir() (string, bool) {
	if nvmDir := stripTrailingSlashes(s.opts.NVMDir); nvmDir != "" {
		if isExistingDir(nvmDir) {
			return canonicalizeRoot(nvmDir), true
		}
		return "", false
	}

	if xdg := stripTrailingSlashes(s.opts.XDGConfigHome); xdg != "" {
		candidate := filepath.Join(xdg, "nvm")
		if isExistingDir(candidate) {
			return canonicalizeRoot(candidate), true
		}
	}

	home := stripTrailingSlashes(s.opts.HomeDir)
	if home != "" {
		for _, rel := range []string{filepath.Join(".config", "nvm"), ".nvm"} {
			candidate := filepath.Join(home, rel)
			if isExistingDir(candidate) {
				return canonicalizeRoot(candidate), true
			}
		}
	}

	return "", false
}

// ExemptPaths returns the canonical $NVM_DIR root (plus the canonical target of
// versions/node when it symlinks outside $NVM_DIR) so active Node executables on
// $PATH are always listed by default when nvm is enabled.
func (s *Source) ExemptPaths() []string {
	root, ok := s.RootDir()
	if !ok {
		return nil
	}
	paths := []string{root}
	versionsDir := filepath.Join(root, "versions", "node")
	if canonVersions := source.CanonicalizeExisting(versionsDir); canonVersions != versionsDir && !source.HasSegmentPrefix(canonVersions, root) {
		paths = append(paths, canonVersions)
	}
	return paths
}

type versionCandidate struct {
	version   string
	path      string
	isSymlink bool
}

// Discover scans modern $NVM_DIR/versions/node/<version> directories and emits
// one path-backed Entry per installed Node.js version containing an executable bin/node.
func (s *Source) Discover(ctx context.Context) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, ok := s.RootDir()
	if !ok {
		return nil, source.ErrUnavailable
	}

	versionsDir := filepath.Join(root, "versions", "node")
	if s.opts.Verbose != nil {
		s.opts.Verbose(fmt.Sprintf("nvm: scanning %s", versionsDir))
	}

	versionEntries, err := os.ReadDir(versionsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil
		}
		if errors.Is(err, fs.ErrPermission) {
			source.WarnPermission(s.opts.Warn, versionsDir, err)
			return nil, nil
		}
		return nil, fmt.Errorf("read directory %s: %w", versionsDir, err)
	}

	candidates := make(map[string]versionCandidate, len(versionEntries))
	canonOrder := make([]string, 0, len(versionEntries))

	for _, de := range versionEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		version := de.Name()
		versionDir := filepath.Join(versionsDir, version)

		dt := de.Type()
		isSymlink := dt&fs.ModeSymlink != 0
		if dt == 0 {
			if linfo, lerr := os.Lstat(versionDir); lerr == nil {
				isSymlink = linfo.Mode()&fs.ModeSymlink != 0
			}
		}

		resolved, err := filepath.EvalSymlinks(versionDir)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, versionDir, err)
			}
			continue
		}
		canonDir := filepath.Clean(resolved)

		info, err := os.Stat(canonDir)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, canonDir, err)
			}
			continue
		}
		if !info.IsDir() {
			continue
		}

		nodeBin := filepath.Join(canonDir, "bin", "node")
		nodeInfo, err := os.Stat(nodeBin)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, nodeBin, err)
			}
			continue
		}
		if !nodeInfo.Mode().IsRegular() || nodeInfo.Mode().Perm()&0o111 == 0 {
			continue
		}

		if existing, dup := candidates[canonDir]; dup {
			if existing.isSymlink && !isSymlink {
				candidates[canonDir] = versionCandidate{
					version:   version,
					path:      versionDir,
					isSymlink: false,
				}
			}
			continue
		}

		candidates[canonDir] = versionCandidate{
			version:   version,
			path:      versionDir,
			isSymlink: isSymlink,
		}
		canonOrder = append(canonOrder, canonDir)
	}

	if len(canonOrder) == 0 {
		return nil, nil
	}

	enricher := s.opts.Enricher
	if enricher == nil {
		enricher = &source.Enricher{}
	}

	entries := make([]model.Entry, 0, len(canonOrder))
	for _, canonDir := range canonOrder {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c := candidates[canonDir]
		entry := model.Entry{
			Source:   sourceName,
			ID:       c.path,
			Name:     c.version,
			Path:     c.path,
			Metadata: map[string]string{"node_version": c.version},
		}
		if err := enricher.Enrich(&entry); err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, c.path, err)
			}
			continue
		}
		entries = append(entries, entry)
	}

	return entries, nil
}

func canonicalizeRoot(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return source.CanonicalizeExisting(p)
}

func stripTrailingSlashes(p string) string {
	if p == "" {
		return ""
	}
	trimmed := strings.TrimRight(p, "/")
	if trimmed == "" {
		return "/"
	}
	return trimmed
}

func isExistingDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}
