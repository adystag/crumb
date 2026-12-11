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
	Workers       int
	IgnoreDir     func(dirPath string) bool
	IgnorePath    func(canonicalPath string) bool
	Enricher      *source.Enricher
	Warn          func(msg string)
	Verbose       func(msg string)
}

// Source discovers executable Entries installed under nvm's modern Node.js
// version layout without invoking the nvm shell function.
type Source struct {
	opts Options
}

var (
	_ source.Source    = (*Source)(nil)
	_ source.PathOwner = (*Source)(nil)
)

// New constructs an nvm Source with the given options.
func New(opts Options) *Source {
	if opts.Workers <= 0 {
		opts.Workers = 1
	}
	return &Source{opts: opts}
}

// Name returns "nvm".
func (s *Source) Name() string {
	return sourceName
}

// OwnedPaths returns the canonical $NVM_DIR path when an nvm root exists.
func (s *Source) OwnedPaths() []string {
	root, ok := s.resolveRoot()
	if !ok {
		return nil
	}
	return []string{root}
}

// Discover scans modern $NVM_DIR/versions/node/<version>/bin directories.
func (s *Source) Discover(ctx context.Context) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	root, ok := s.resolveRoot()
	if !ok {
		return nil, source.ErrUnavailable
	}

	dirs, versionByDir, err := s.prepareBinDirs(ctx, root)
	if err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, nil
	}

	enricher := s.opts.Enricher
	if enricher == nil {
		enricher = &source.Enricher{}
	}

	poolSize := min(s.opts.Workers, len(dirs))
	if s.opts.Verbose != nil {
		s.opts.Verbose(fmt.Sprintf("nvm: scanning %d directories with %d workers", len(dirs), poolSize))
	}

	return source.ScanDirs(ctx, dirs, s.opts.Workers, func(ctx context.Context, dir string) ([]model.Entry, error) {
		version := versionByDir[dir]
		return source.ScanExecDir(ctx, dir, source.DirScanOptions{
			SourceName: sourceName,
			IgnorePath: s.opts.IgnorePath,
			Enricher:   enricher,
			Warn:       s.opts.Warn,
			Metadata: func(string) map[string]string {
				return map[string]string{"node_version": version}
			},
		})
	})
}

func (s *Source) prepareBinDirs(ctx context.Context, root string) ([]string, map[string]string, error) {
	if s.isDirIgnored(root) {
		return nil, nil, nil
	}

	versionsDir := filepath.Join(root, "versions", "node")
	if s.isDirIgnored(versionsDir) {
		return nil, nil, nil
	}

	versionEntries, err := os.ReadDir(versionsDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil, nil
		}
		if errors.Is(err, fs.ErrPermission) {
			source.WarnPermission(s.opts.Warn, versionsDir, err)
			return nil, nil, nil
		}
		return nil, nil, fmt.Errorf("read directory %s: %w", versionsDir, err)
	}

	dirs := make([]string, 0, len(versionEntries))
	versionByDir := make(map[string]string, len(versionEntries))

	for _, de := range versionEntries {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}

		version := de.Name()
		versionDir := filepath.Join(versionsDir, version)
		if s.isDirIgnored(versionDir) {
			continue
		}

		binDir := filepath.Join(versionDir, "bin")
		if s.isDirIgnored(binDir) {
			continue
		}

		resolved, err := filepath.EvalSymlinks(binDir)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, binDir, err)
			}
			continue
		}
		canonBin := filepath.Clean(resolved)
		if s.isDirIgnored(canonBin) {
			continue
		}

		info, err := os.Stat(canonBin)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, canonBin, err)
			}
			continue
		}
		if !info.IsDir() {
			continue
		}

		if _, dup := versionByDir[canonBin]; dup {
			continue
		}
		versionByDir[canonBin] = version
		dirs = append(dirs, canonBin)
	}

	return dirs, versionByDir, nil
}

func (s *Source) isDirIgnored(dir string) bool {
	ignoreDir := s.opts.IgnoreDir
	if ignoreDir == nil {
		ignoreDir = s.opts.IgnorePath
	}
	return ignoreDir != nil && ignoreDir(dir)
}

func (s *Source) resolveRoot() (string, bool) {
	if nvmDir := stripTrailingSlashes(s.opts.NVMDir); nvmDir != "" {
		if isExistingDir(nvmDir) {
			return source.CanonicalizeExisting(nvmDir), true
		}
		return "", false
	}

	if xdg := stripTrailingSlashes(s.opts.XDGConfigHome); xdg != "" {
		candidate := filepath.Join(xdg, "nvm")
		if isExistingDir(candidate) {
			return source.CanonicalizeExisting(candidate), true
		}
	}

	home := stripTrailingSlashes(s.opts.HomeDir)
	if home != "" {
		for _, rel := range []string{filepath.Join(".config", "nvm"), ".nvm"} {
			candidate := filepath.Join(home, rel)
			if isExistingDir(candidate) {
				return source.CanonicalizeExisting(candidate), true
			}
		}
	}

	return "", false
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
