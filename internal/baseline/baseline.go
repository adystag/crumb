// Package baseline manages Crumb's schema-versioned Baseline storage and inspection.
package baseline

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/adystag/crumb/internal/model"
)

// CurrentSchemaVersion is the supported Baseline JSON envelope schema version.
const CurrentSchemaVersion = 1

var (
	// ErrNotFound indicates no Baseline file exists at the resolved path.
	ErrNotFound = errors.New("baseline not found")
	// ErrUnsupportedSchema indicates the Baseline schema_version is not supported by this version of Crumb.
	ErrUnsupportedSchema = errors.New("unsupported baseline schema version")
	// ErrInvalid indicates the Baseline file is malformed or fails validation.
	ErrInvalid = errors.New("invalid baseline")
)

type entryKey struct {
	source string
	id     string
}

// Entry stores only the stable identity fields of a baselined Entry.
type Entry struct {
	Source string `json:"source"`
	ID     string `json:"id"`
	Name   string `json:"name"`
	Path   string `json:"path,omitempty"`
}

// Baseline represents the schema-versioned reference snapshot of pre-existing Entries.
type Baseline struct {
	SchemaVersion int       `json:"schema_version"`
	CreatedAt     time.Time `json:"created_at"`
	CrumbVersion  string    `json:"crumb_version"`
	Sources       []string  `json:"sources"`
	Entries       []Entry   `json:"items"`

	index map[entryKey]struct{}
}

// SourceCount pairs a Source name with its Entry count in a Baseline.
type SourceCount struct {
	Source string `json:"source"`
	Count  int    `json:"count"`
}

// Status holds read-only Baseline inspection metadata.
type Status struct {
	Path          string        `json:"path"`
	Exists        bool          `json:"exists"`
	CreatedAt     time.Time     `json:"created_at,omitzero"`
	CrumbVersion  string        `json:"crumb_version,omitempty"`
	SchemaVersion int           `json:"schema_version,omitempty"`
	TotalEntries  int           `json:"total_entries"`
	Sources       []SourceCount `json:"sources,omitempty"`
}

// PathOptions configures Baseline path resolution precedence.
type PathOptions struct {
	FlagPath     string
	FlagSet      bool
	EnvBaseline  string
	XDGStateHome string
	HomeDir      string
}

// ResolvePath resolves the Baseline file location following:
// --baseline > CRUMB_BASELINE > $XDG_STATE_HOME/crumb/baseline.json > ~/.local/state/crumb/baseline.json.
func ResolvePath(opts PathOptions) (string, error) {
	if opts.FlagSet {
		p := strings.TrimSpace(opts.FlagPath)
		if p == "" {
			return "", errors.New("baseline path must not be empty")
		}
		return expandPath(p, opts.HomeDir)
	}

	if env := strings.TrimSpace(opts.EnvBaseline); env != "" {
		return expandPath(env, opts.HomeDir)
	}

	if xdg := strings.TrimSpace(opts.XDGStateHome); xdg != "" {
		expanded, err := expandPath(xdg, opts.HomeDir)
		if err != nil {
			return "", err
		}
		if filepath.IsAbs(expanded) {
			return filepath.Join(expanded, "crumb", "baseline.json"), nil
		}
	}

	home, err := resolveHomeDir(opts.HomeDir)
	if err != nil {
		return "", fmt.Errorf("resolve home directory for baseline: %w", err)
	}
	return filepath.Join(home, ".local", "state", "crumb", "baseline.json"), nil
}

// New constructs a canonically sorted Baseline from discovered Entries.
func New(createdAt time.Time, crumbVersion string, sources []string, entries []model.Entry) *Baseline {
	normSources := make([]string, 0, len(sources))
	seenSrc := make(map[string]struct{}, len(sources))
	for _, s := range sources {
		if s == "" {
			continue
		}
		if _, ok := seenSrc[s]; ok {
			continue
		}
		seenSrc[s] = struct{}{}
		normSources = append(normSources, s)
	}
	slices.Sort(normSources)

	baseEntries := make([]Entry, 0, len(entries))
	idx := make(map[entryKey]struct{}, len(entries))
	for _, e := range entries {
		k := entryKey{source: e.Source, id: e.ID}
		if _, ok := idx[k]; ok {
			continue
		}
		idx[k] = struct{}{}
		baseEntries = append(baseEntries, Entry{
			Source: e.Source,
			ID:     e.ID,
			Name:   e.Name,
			Path:   e.Path,
		})
	}
	slices.SortFunc(baseEntries, func(a, b Entry) int {
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})

	return &Baseline{
		SchemaVersion: CurrentSchemaVersion,
		CreatedAt:     createdAt.UTC().Truncate(time.Second),
		CrumbVersion:  crumbVersion,
		Sources:       normSources,
		Entries:       baseEntries,
		index:         idx,
	}
}

// Contains reports whether (source, id) is recorded in the Baseline.
func (b *Baseline) Contains(source, id string) bool {
	if b == nil {
		return false
	}
	if b.index != nil {
		_, ok := b.index[entryKey{source: source, id: id}]
		return ok
	}
	for _, it := range b.Entries {
		if it.Source == source && it.ID == id {
			return true
		}
	}
	return false
}

// Save atomically writes b as JSON to path, creating parent directories as needed
// and removing any temporary file on error or context cancellation without
// modifying an existing file at path.
func Save(ctx context.Context, path string, b *Baseline) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if b == nil {
		return fmt.Errorf("%w: nil baseline", ErrInvalid)
	}

	canonical := *b
	canonical.SchemaVersion = CurrentSchemaVersion
	canonical.CreatedAt = canonical.CreatedAt.UTC().Truncate(time.Second)
	if canonical.Sources == nil {
		canonical.Sources = []string{}
	} else {
		canonical.Sources = slices.Clone(canonical.Sources)
		slices.Sort(canonical.Sources)
	}
	if canonical.Entries == nil {
		canonical.Entries = []Entry{}
	} else {
		canonical.Entries = slices.Clone(canonical.Entries)
		slices.SortFunc(canonical.Entries, func(a, c Entry) int {
			if d := cmp.Compare(a.Source, c.Source); d != 0 {
				return d
			}
			return cmp.Compare(a.ID, c.ID)
		})
	}

	payload, err := json.MarshalIndent(&canonical, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal baseline: %w", err)
	}
	payload = append(payload, '\n')

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create baseline directory: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	tmp, err := os.CreateTemp(dir, ".baseline-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp baseline: %w", err)
	}
	tmpPath := tmp.Name()
	closed := false
	committed := false
	defer func() {
		if !closed {
			_ = tmp.Close() // safe: best-effort file descriptor cleanup on error path
		}
		if !committed {
			_ = os.Remove(tmpPath) // safe: best-effort temp file cleanup on error/cancel
		}
	}()

	if _, err := tmp.Write(payload); err != nil {
		return fmt.Errorf("write temp baseline: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("sync temp baseline: %w", err)
	}
	if err := tmp.Close(); err != nil {
		closed = true
		return fmt.Errorf("close temp baseline: %w", err)
	}
	closed = true

	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return fmt.Errorf("rename temp baseline: %w", err)
	}
	committed = true
	return nil
}

// Load reads and validates a Baseline file from path.
func Load(path string) (*Baseline, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %w", ErrNotFound, err)
		}
		return nil, fmt.Errorf("read baseline %s: %w", path, err)
	}

	var header struct {
		SchemaVersion int `json:"schema_version"`
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if err := dec.Decode(&header); err != nil {
		return nil, fmt.Errorf("%w: decode JSON: %w", ErrInvalid, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return nil, fmt.Errorf("%w: trailing data after JSON object", ErrInvalid)
	}
	if header.SchemaVersion != CurrentSchemaVersion {
		return nil, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedSchema, header.SchemaVersion, CurrentSchemaVersion)
	}

	var b Baseline
	strict := json.NewDecoder(bytes.NewReader(data))
	strict.DisallowUnknownFields()
	if err := strict.Decode(&b); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalid, err)
	}

	b.index = make(map[entryKey]struct{}, len(b.Entries))
	for _, it := range b.Entries {
		b.index[entryKey{source: it.Source, id: it.ID}] = struct{}{}
	}
	return &b, nil
}

// Inspect summarizes read-only metadata and per-Source Entry counts for b.
func Inspect(b *Baseline, path string) Status {
	if b == nil {
		return Status{Path: path}
	}

	counts := make(map[string]int, len(b.Sources))
	for _, s := range b.Sources {
		counts[s] = 0
	}
	for _, it := range b.Entries {
		counts[it.Source]++
	}

	sources := make([]SourceCount, 0, len(counts))
	for s, c := range counts {
		sources = append(sources, SourceCount{Source: s, Count: c})
	}
	slices.SortFunc(sources, func(a, c SourceCount) int {
		return cmp.Compare(a.Source, c.Source)
	})

	return Status{
		Path:          path,
		Exists:        true,
		CreatedAt:     b.CreatedAt,
		CrumbVersion:  b.CrumbVersion,
		SchemaVersion: b.SchemaVersion,
		TotalEntries:  len(b.Entries),
		Sources:       sources,
	}
}

func expandPath(p, homeOverride string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home, err := resolveHomeDir(homeOverride)
		if err != nil {
			return "", fmt.Errorf("expand home directory in %q: %w", p, err)
		}
		if p == "~" {
			return filepath.Clean(home), nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return filepath.Clean(p), nil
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
