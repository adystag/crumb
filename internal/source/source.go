// Package source defines Crumb's Source contracts, worker bounds, and metadata enrichment.
package source

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"os/user"
	"strconv"
	"sync"
	"syscall"

	"github.com/adystag/crumb/internal/model"
)

// ErrUnavailable indicates a built-in Source ecosystem is absent on the host.
var ErrUnavailable = errors.New("source unavailable")

// Source discovers installed Entries within an ecosystem.
type Source interface {
	Name() string
	Discover(ctx context.Context) ([]model.Entry, error)
}

// PathOwner is optionally implemented by built-in Sources that claim ownership
// over specific filesystem directories so $PATH skips them.
type PathOwner interface {
	OwnedPaths() []string
}

// SoftNofile queries the process RLIMIT_NOFILE soft limit.
func SoftNofile() (uint64, error) {
	var rlim syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &rlim); err != nil {
		return 0, fmt.Errorf("get rlimit nofile: %w", err)
	}
	return rlim.Cur, nil
}

// MaxFDWorkers returns the file-descriptor worker ceiling max(1, softNofile/8).
func MaxFDWorkers(softNofile uint64) int {
	cap64 := max(1, softNofile/8)
	if cap64 > uint64(math.MaxInt) {
		return math.MaxInt
	}
	return int(cap64)
}

// DefaultWorkers computes min(clamp(gomaxprocs, 1, 16), max(1, softNofile/8)).
func DefaultWorkers(gomaxprocs int, softNofile uint64) int {
	cpuCap := min(max(gomaxprocs, 1), 16)
	return min(cpuCap, MaxFDWorkers(softNofile))
}

// ClampWorkers validates a user-requested worker count (>= 1) and clamps it to MaxFDWorkers.
func ClampWorkers(requested int, softNofile uint64) (int, error) {
	if requested <= 0 {
		return 0, fmt.Errorf("concurrency must be >= 1, got %d", requested)
	}
	return min(requested, MaxFDWorkers(softNofile)), nil
}

// Enricher populates ls -l filesystem metadata on Entries via os.Lstat and os.Readlink,
// caching UID and GID name resolutions for the lifetime of the run.
// Its zero value is ready for concurrent use when referenced by pointer (*Enricher).
type Enricher struct {
	LookupUID func(uid string) (string, error)
	LookupGID func(gid string) (string, error)

	mu   sync.RWMutex
	uids map[uint32]string
	gids map[uint32]string
}

// Enrich populates Mode, Size, ModTime, Owner, Group, and SymlinkTarget on entry
// using entry.Path.
func (e *Enricher) Enrich(entry *model.Entry) error {
	info, err := os.Lstat(entry.Path)
	if err != nil {
		return err
	}

	mode := info.Mode()
	size := info.Size()
	modTime := info.ModTime()

	var target string
	if mode&fs.ModeSymlink != 0 {
		t, err := os.Readlink(entry.Path)
		if err != nil {
			return err
		}
		target = t
	}

	entry.Mode = mode
	entry.Size = &size
	entry.ModTime = &modTime
	entry.SymlinkTarget = target

	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		entry.Owner = e.resolveID(st.Uid, &e.uids, e.LookupUID, defaultLookupUID)
		entry.Group = e.resolveID(st.Gid, &e.gids, e.LookupGID, defaultLookupGID)
	}

	return nil
}

func (e *Enricher) resolveID(
	id uint32,
	cache *map[uint32]string,
	customLookup func(string) (string, error),
	defaultLookup func(string) (string, error),
) string {
	e.mu.RLock()
	if name, ok := (*cache)[id]; ok {
		e.mu.RUnlock()
		return name
	}
	e.mu.RUnlock()

	idStr := strconv.FormatUint(uint64(id), 10)
	lookup := customLookup
	if lookup == nil {
		lookup = defaultLookup
	}
	name, err := lookup(idStr)
	if err != nil || name == "" {
		name = idStr
	}

	e.mu.Lock()
	if *cache == nil {
		*cache = make(map[uint32]string)
	}
	if existing, ok := (*cache)[id]; ok {
		e.mu.Unlock()
		return existing
	}
	(*cache)[id] = name
	e.mu.Unlock()
	return name
}

func defaultLookupUID(uid string) (string, error) {
	u, err := user.LookupId(uid)
	if err != nil {
		return "", err
	}
	return u.Username, nil
}

func defaultLookupGID(gid string) (string, error) {
	g, err := user.LookupGroupId(gid)
	if err != nil {
		return "", err
	}
	return g.Name, nil
}
