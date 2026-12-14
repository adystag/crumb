// Package audit orchestrates concurrent Source discovery, deduplication, and sorting.
package audit

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

// BaselineIndex checks whether a discovered (source, id) pair is recorded in a Baseline.
type BaselineIndex interface {
	Contains(source, id string) bool
}

// Evaluator determines whether discovered Entries match Exempt rules.
type Evaluator interface {
	IsExempt(source, path string) bool
}

// SourceError records a failure from a single enabled Source.
type SourceError struct {
	Source string
	Err    error
}

// Result holds the merged outcome of running enabled Sources.
type Result struct {
	Entries          []model.Entry
	Succeeded        int
	SucceededSources []string
	SourceErrors     []SourceError
}

// Runner executes enabled Sources concurrently up to Workers.
type Runner struct {
	Workers int
}

type sourceOutcome struct {
	name    string
	entries []model.Entry
	err     error
}

// Run executes all provided Sources concurrently, deduplicates overlapping
// canonical paths in favor of specialized Sources, and sorts Entries canonically.
func (r Runner) Run(ctx context.Context, sources []source.Source) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if len(sources) == 0 {
		return Result{}, nil
	}

	workers := r.Workers
	if workers <= 0 {
		workers = 1
	}
	poolSize := min(workers, len(sources))

	outcomes := make([]sourceOutcome, len(sources))
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(poolSize)
	for range poolSize {
		go func() {
			defer wg.Done()
			for {
				if ctx.Err() != nil {
					return
				}
				idx := int(next.Add(1) - 1)
				if idx >= len(sources) {
					return
				}
				src := sources[idx]
				entries, err := src.Discover(ctx)
				outcomes[idx] = sourceOutcome{
					name:    src.Name(),
					entries: entries,
					err:     err,
				}
			}
		}()
	}
	wg.Wait()

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	var res Result
	specializedPaths := make(map[string]struct{})
	var rawEntries []model.Entry

	for _, out := range outcomes {
		if out.err != nil {
			if errors.Is(out.err, source.ErrUnavailable) {
				continue
			}
			res.SourceErrors = append(res.SourceErrors, SourceError{
				Source: out.name,
				Err:    out.err,
			})
			continue
		}
		res.Succeeded++
		res.SucceededSources = append(res.SucceededSources, out.name)
		for _, e := range out.entries {
			if e.Source != "path" && e.Path != "" {
				specializedPaths[source.CanonicalEntryPath(e)] = struct{}{}
			}
			rawEntries = append(rawEntries, e)
		}
	}

	res.Entries = make([]model.Entry, 0, len(rawEntries))
	for _, e := range rawEntries {
		if e.Source == "path" && e.Path != "" {
			if _, owned := specializedPaths[source.CanonicalEntryPath(e)]; owned {
				continue
			}
		}
		res.Entries = append(res.Entries, e)
	}

	slices.Sort(res.SucceededSources)
	model.SortEntries(res.Entries)
	return res, nil
}

// Evaluate filters discovered Entries against Baseline suppression,
// Exempt Paths, Exempt Sources, and --all.
func Evaluate(entries []model.Entry, b BaselineIndex, rules Evaluator, includeAll bool) []model.Entry {
	filtered := make([]model.Entry, 0, len(entries))
	for _, e := range entries {
		if includeAll || b == nil {
			filtered = append(filtered, e)
			continue
		}
		if !b.Contains(e.Source, e.ID) {
			filtered = append(filtered, e)
			continue
		}
		if rules != nil && rules.IsExempt(e.Source, e.Path) {
			filtered = append(filtered, e)
		}
	}
	return filtered
}
