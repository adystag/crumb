package source

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"

	"github.com/adystag/crumb/internal/model"
)

// DirScanOptions configures sequential executable scanning within a single directory.
type DirScanOptions struct {
	SourceName string
	IgnorePath func(canonicalPath string) bool
	Enricher   *Enricher
	Warn       func(msg string)
	Metadata   func(entryName string) map[string]string
}

// ScanDirs executes scanDir concurrently over dirs using up to workers goroutines
// and returns the flattened results.
func ScanDirs(
	ctx context.Context,
	dirs []string,
	workers int,
	scanDir func(context.Context, string) ([]model.Entry, error),
) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(dirs) == 0 {
		return nil, nil
	}
	if workers <= 0 {
		workers = 1
	}
	poolSize := min(workers, len(dirs))

	scanCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	results := make([][]model.Entry, len(dirs))
	var next atomic.Int64
	var errOnce sync.Once
	var firstErr error

	var wg sync.WaitGroup
	wg.Add(poolSize)
	for range poolSize {
		go func() {
			defer wg.Done()
			for {
				if scanCtx.Err() != nil {
					return
				}
				idx := int(next.Add(1) - 1)
				if idx >= len(dirs) {
					return
				}
				entries, err := scanDir(scanCtx, dirs[idx])
				if err != nil {
					errOnce.Do(func() {
						firstErr = err
						cancel()
					})
					return
				}
				results[idx] = entries
			}
		}()
	}
	wg.Wait()

	if firstErr != nil {
		return nil, firstErr
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	total := 0
	for _, r := range results {
		total += len(r)
	}
	out := make([]model.Entry, 0, total)
	for _, r := range results {
		out = append(out, r...)
	}
	return out, nil
}

// ScanExecDir scans a single canonical directory sequentially for qualifying
// executables (regular files or symlinks resolving to regular files with 0o111)
// and enriches each Entry via os.Lstat and os.Readlink.
func ScanExecDir(ctx context.Context, dir string, opts DirScanOptions) ([]model.Entry, error) {
	dirEntries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			return nil, nil
		}
		if errors.Is(err, fs.ErrPermission) {
			WarnPermission(opts.Warn, dir, err)
			return nil, nil
		}
		return nil, fmt.Errorf("read directory %s: %w", dir, err)
	}

	enricher := opts.Enricher
	if enricher == nil {
		enricher = &Enricher{}
	}

	var entries []model.Entry
	for _, de := range dirEntries {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		dt := de.Type()
		if dt.IsDir() {
			continue
		}
		if dt != 0 && !dt.IsRegular() && dt&fs.ModeSymlink == 0 {
			continue
		}

		name := de.Name()
		fullPath := filepath.Join(dir, name)
		if opts.IgnorePath != nil && opts.IgnorePath(fullPath) {
			continue
		}

		statInfo, err := os.Stat(fullPath)
		if err != nil {
			if errors.Is(err, fs.ErrPermission) {
				WarnPermission(opts.Warn, fullPath, err)
			}
			continue
		}
		if !statInfo.Mode().IsRegular() || statInfo.Mode().Perm()&0o111 == 0 {
			continue
		}

		entry := model.Entry{
			Source: opts.SourceName,
			ID:     fullPath,
			Name:   name,
			Path:   fullPath,
		}
		if opts.Metadata != nil {
			entry.Metadata = opts.Metadata(name)
		}
		if err := enricher.Enrich(&entry); err != nil {
			if errors.Is(err, fs.ErrPermission) {
				WarnPermission(opts.Warn, fullPath, err)
			}
			continue
		}

		entries = append(entries, entry)
	}

	return entries, nil
}

// WarnPermission emits a formatted non-fatal permission warning if warn is non-nil.
func WarnPermission(warn func(string), path string, err error) {
	if warn != nil {
		warn(fmt.Sprintf("crumb: warning: %s: %v", path, err))
	}
}

// CanonicalizeExisting cleans p and resolves existing symlinks when possible.
func CanonicalizeExisting(p string) string {
	clean := filepath.Clean(p)
	if resolved, err := filepath.EvalSymlinks(clean); err == nil {
		return filepath.Clean(resolved)
	}
	return clean
}

// CanonicalEntryPath returns e.Path with its parent directory's symlinks
// resolved and cleaned, without chasing a non-directory leaf symlink.
// It returns "" when e.Path is empty.
func CanonicalEntryPath(e model.Entry) string {
	if e.Path == "" {
		return ""
	}
	clean := filepath.Clean(e.Path)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if resolvedDir, err := filepath.EvalSymlinks(dir); err == nil {
		return filepath.Join(filepath.Clean(resolvedDir), base)
	}
	return clean
}

// HasSegmentPrefix reports whether path equals prefix or is a strict descendant
// under prefix on a '/' segment boundary.
func HasSegmentPrefix(path, prefix string) bool {
	if prefix == "/" {
		return strings.HasPrefix(path, "/")
	}
	return path == prefix || strings.HasPrefix(path, prefix+"/")
}
