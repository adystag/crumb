// Package pathsrc implements the built-in $PATH Source for Crumb.
package pathsrc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

const sourceName = "path"

// Options configures a $PATH Source.
type Options struct {
	PathEnv    string
	Workers    int
	OwnedPaths []string
	IgnoreDir  func(dirPath string) bool
	IgnorePath func(canonicalPath string) bool
	Enricher   *source.Enricher
	Warn       func(msg string)
	Verbose    func(msg string)
}

// Source discovers executable Entries across $PATH directories.
type Source struct {
	opts       Options
	ownedPaths []string
}

var _ source.Source = (*Source)(nil)

// New constructs a $PATH Source with the given options.
func New(opts Options) *Source {
	if opts.Workers <= 0 {
		opts.Workers = 1
	}
	owned := make([]string, 0, len(opts.OwnedPaths))
	for _, p := range opts.OwnedPaths {
		if p == "" {
			continue
		}
		owned = append(owned, source.CanonicalizeExisting(p))
	}
	return &Source{
		opts:       opts,
		ownedPaths: owned,
	}
}

// Name returns "path".
func (s *Source) Name() string {
	return sourceName
}

// Discover prepares $PATH directories and scans them concurrently up to Workers.
func (s *Source) Discover(ctx context.Context) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	dirs := s.prepareDirs(ctx)
	if err := ctx.Err(); err != nil {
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
		s.opts.Verbose(fmt.Sprintf("path: scanning %d directories with %d workers", len(dirs), poolSize))
	}

	scanOpts := source.DirScanOptions{
		SourceName: sourceName,
		IgnorePath: s.opts.IgnorePath,
		Enricher:   enricher,
		Warn:       s.opts.Warn,
	}
	return source.ScanDirs(ctx, dirs, s.opts.Workers, func(ctx context.Context, dir string) ([]model.Entry, error) {
		return source.ScanExecDir(ctx, dir, scanOpts)
	})
}

func (s *Source) prepareDirs(ctx context.Context) []string {
	if s.opts.PathEnv == "" {
		return nil
	}

	segments := strings.Split(s.opts.PathEnv, ":")
	dirs := make([]string, 0, len(segments))
	seen := make(map[string]struct{}, len(segments))

	for _, seg := range segments {
		if ctx.Err() != nil {
			return nil
		}
		if seg == "" || !filepath.IsAbs(seg) {
			continue
		}
		cleanSeg := filepath.Clean(seg)
		if s.isIgnoredOrOwned(cleanSeg) {
			continue
		}

		resolved, err := filepath.EvalSymlinks(cleanSeg)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				source.WarnPermission(s.opts.Warn, cleanSeg, err)
			}
			continue
		}
		canonDir := filepath.Clean(resolved)
		if s.isIgnoredOrOwned(canonDir) {
			continue
		}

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

		if _, dup := seen[canonDir]; dup {
			continue
		}
		seen[canonDir] = struct{}{}
		dirs = append(dirs, canonDir)
	}

	return dirs
}

func (s *Source) isIgnoredOrOwned(dir string) bool {
	for _, owned := range s.ownedPaths {
		if source.HasSegmentPrefix(dir, owned) {
			return true
		}
	}
	ignoreDir := s.opts.IgnoreDir
	if ignoreDir == nil {
		ignoreDir = s.opts.IgnorePath
	}
	if ignoreDir != nil && ignoreDir(dir) {
		return true
	}
	return false
}
