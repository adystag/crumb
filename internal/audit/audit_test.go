package audit_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/audit"
	"github.com/adystag/crumb/internal/baseline"
	"github.com/adystag/crumb/internal/filter"
	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

type fakeSource struct {
	name    string
	entries []model.Entry
	err     error
}

func (f fakeSource) Name() string { return f.name }
func (f fakeSource) Discover(ctx context.Context) ([]model.Entry, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return f.entries, f.err
}

func TestRunnerAggregatesSortsAndDeduplicatesOverlappingPaths(t *testing.T) {
	dir := t.TempDir()
	sharedBin := filepath.Join(dir, "tsc")
	if err := os.WriteFile(sharedBin, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	runner := audit.Runner{Workers: 4}
	res, err := runner.Run(t.Context(), []source.Source{
		fakeSource{
			name: "path",
			entries: []model.Entry{
				{Source: "path", ID: "/usr/bin/rg", Name: "rg", Path: "/usr/bin/rg"},
				{Source: "path", ID: sharedBin, Name: "tsc", Path: sharedBin},
			},
		},
		fakeSource{
			name: "nvm",
			entries: []model.Entry{
				{Source: "nvm", ID: sharedBin, Name: "tsc", Path: sharedBin},
			},
		},
		fakeSource{
			name: "flatpak",
			err:  source.ErrUnavailable,
		},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(res.SourceErrors) != 0 {
		t.Errorf("SourceErrors = %v, want empty", res.SourceErrors)
	}
	if res.Succeeded != 2 {
		t.Errorf("Succeeded = %d, want 2 (path + nvm; unavailable flatpak omitted)", res.Succeeded)
	}

	if len(res.Entries) != 2 {
		t.Fatalf("len(Entries) = %d (%+v), want 2", len(res.Entries), res.Entries)
	}
	if res.Entries[0].Source != "nvm" || res.Entries[0].ID != sharedBin {
		t.Errorf("Entries[0] = (%q, %q), want (nvm, %q)", res.Entries[0].Source, res.Entries[0].ID, sharedBin)
	}
	if res.Entries[1].Source != "path" || res.Entries[1].ID != "/usr/bin/rg" {
		t.Errorf("Entries[1] = (%q, %q), want (path, /usr/bin/rg)", res.Entries[1].Source, res.Entries[1].ID)
	}
}

func TestRunnerDeduplicatesPluginCanonicalPathOverPathThroughDirAlias(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	otherDir := filepath.Join(root, "other")
	for _, d := range []string{realDir, otherDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	aliasDir := filepath.Join(root, "alias")
	if err := os.Symlink(realDir, aliasDir); err != nil {
		t.Fatal(err)
	}

	realBin := filepath.Join(realDir, "rg")
	aliasBin := filepath.Join(aliasDir, "rg")
	shadowBin := filepath.Join(otherDir, "rg")
	for _, p := range []string{realBin, shadowBin} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	res, err := (audit.Runner{Workers: 2}).Run(t.Context(), []source.Source{
		fakeSource{
			name: "path",
			entries: []model.Entry{
				{Source: "path", ID: realBin, Name: "rg", Path: realBin},
				{Source: "path", ID: shadowBin, Name: "rg", Path: shadowBin},
			},
		},
		fakeSource{
			name: "cargo",
			entries: []model.Entry{
				{Source: "cargo", ID: realBin, Name: "rg", Path: aliasBin},
			},
		},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("len(Entries) = %d (%+v), want 2", len(res.Entries), res.Entries)
	}
	if res.Entries[0].Source != "cargo" || res.Entries[0].ID != realBin {
		t.Errorf("Entries[0] = (%q, %q), want (cargo, %q)", res.Entries[0].Source, res.Entries[0].ID, realBin)
	}
	if res.Entries[1].Source != "path" || res.Entries[1].ID != shadowBin {
		t.Errorf("Entries[1] = (%q, %q), want (path, %q)", res.Entries[1].Source, res.Entries[1].ID, shadowBin)
	}
}

func TestRunnerTracksSourceFailures(t *testing.T) {
	boom := errors.New("boom")
	runner := audit.Runner{Workers: 2}
	res, err := runner.Run(t.Context(), []source.Source{
		fakeSource{name: "path", entries: []model.Entry{{Source: "path", ID: "/usr/bin/ls", Name: "ls"}}},
		fakeSource{name: "broken", err: boom},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	if res.Succeeded != 1 {
		t.Errorf("Succeeded = %d, want 1", res.Succeeded)
	}
	if len(res.SourceErrors) != 1 || res.SourceErrors[0].Source != "broken" {
		t.Errorf("SourceErrors = %+v, want 1 error for 'broken'", res.SourceErrors)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "ls" {
		t.Errorf("Entries = %+v, want [ls]", res.Entries)
	}
}

func TestRunnerRecordsSortedSucceededSources(t *testing.T) {
	runner := audit.Runner{Workers: 3}
	res, err := runner.Run(t.Context(), []source.Source{
		fakeSource{name: "path", entries: []model.Entry{{Source: "path", ID: "/usr/bin/ls", Name: "ls"}}},
		fakeSource{name: "nvm"}, // empty but succeeded
		fakeSource{name: "flatpak", err: source.ErrUnavailable},
		fakeSource{name: "broken", err: errors.New("boom")},
	})
	if err != nil {
		t.Fatalf("Run() error: %v", err)
	}
	want := []string{"nvm", "path"}
	if !slices.Equal(res.SucceededSources, want) {
		t.Errorf("SucceededSources = %v, want %v", res.SucceededSources, want)
	}
}

type hookSource struct {
	name     string
	discover func(ctx context.Context) ([]model.Entry, error)
}

func (h hookSource) Name() string { return h.name }
func (h hookSource) Discover(ctx context.Context) ([]model.Entry, error) {
	return h.discover(ctx)
}

func TestRunnerBoundedConcurrencyAndContextCancellation(t *testing.T) {
	t.Run("runs enabled sources concurrently", func(t *testing.T) {
		const count = 3
		entered := make(chan string, count)
		release := make(chan struct{})

		sources := make([]source.Source, 0, count)
		for _, name := range []string{"path", "nvm", "flatpak"} {
			n := name
			sources = append(sources, hookSource{
				name: n,
				discover: func(ctx context.Context) ([]model.Entry, error) {
					entered <- n
					select {
					case <-release:
						return []model.Entry{{Source: n, ID: n + "-id", Name: n}}, nil
					case <-ctx.Done():
						return nil, ctx.Err()
					}
				},
			})
		}

		type runOut struct {
			res audit.Result
			err error
		}
		done := make(chan runOut, 1)
		go func() {
			res, err := (audit.Runner{Workers: count}).Run(t.Context(), sources)
			done <- runOut{res: res, err: err}
		}()

		for range count {
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				close(release)
				t.Fatal("sources did not execute concurrently within timeout")
			}
		}
		close(release)

		out := <-done
		if out.err != nil {
			t.Fatalf("Run() error: %v", out.err)
		}
		if out.res.Succeeded != count || len(out.res.Entries) != count {
			t.Fatalf("got Succeeded=%d Entries=%d, want %d", out.res.Succeeded, len(out.res.Entries), count)
		}
	})

	t.Run("bounds concurrent sources to Workers", func(t *testing.T) {
		const (
			total   = 6
			workers = 2
		)
		var active atomic.Int32
		var maxActive atomic.Int32
		var completed atomic.Int32

		sources := make([]source.Source, 0, total)
		for i := range total {
			name := string(rune('a' + i))
			sources = append(sources, hookSource{
				name: name,
				discover: func(ctx context.Context) ([]model.Entry, error) {
					cur := active.Add(1)
					for {
						prev := maxActive.Load()
						if cur <= prev || maxActive.CompareAndSwap(prev, cur) {
							break
						}
					}
					time.Sleep(15 * time.Millisecond)
					active.Add(-1)
					completed.Add(1)
					return []model.Entry{{Source: name, ID: name, Name: name}}, nil
				},
			})
		}

		res, err := (audit.Runner{Workers: workers}).Run(t.Context(), sources)
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if completed.Load() != total || res.Succeeded != total {
			t.Fatalf("completed=%d succeeded=%d, want %d", completed.Load(), res.Succeeded, total)
		}
		if got := maxActive.Load(); got > workers {
			t.Errorf("max concurrent sources = %d, exceeds Workers=%d", got, workers)
		}
	})

	t.Run("cancels active and skips queued sources on context cancel", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		const workers = 2
		started := make(chan struct{}, workers)
		var totalStarted atomic.Int32

		sources := make([]source.Source, 0, 5)
		for i := range 5 {
			name := string(rune('a' + i))
			sources = append(sources, hookSource{
				name: name,
				discover: func(ctx context.Context) ([]model.Entry, error) {
					totalStarted.Add(1)
					select {
					case started <- struct{}{}:
					default:
					}
					<-ctx.Done()
					return nil, ctx.Err()
				},
			})
		}

		errCh := make(chan error, 1)
		go func() {
			_, err := (audit.Runner{Workers: workers}).Run(ctx, sources)
			errCh <- err
		}()

		for range workers {
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("workers did not start")
			}
		}
		cancel()

		select {
		case err := <-errCh:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("Run() err = %v, want context.Canceled", err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("Run() did not return promptly after cancellation")
		}

		if got := totalStarted.Load(); got != workers {
			t.Errorf("totalStarted = %d, want %d (queued sources should not start after cancel)", got, workers)
		}
	})
}

func TestRunnerErrUnavailableAndAllFailed(t *testing.T) {
	t.Run("all ErrUnavailable yields zero succeeded and zero errors", func(t *testing.T) {
		res, err := (audit.Runner{Workers: 2}).Run(t.Context(), []source.Source{
			fakeSource{name: "nvm", err: source.ErrUnavailable},
			fakeSource{name: "flatpak", err: source.ErrUnavailable},
		})
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if res.Succeeded != 0 || len(res.SourceErrors) != 0 || len(res.Entries) != 0 || len(res.SucceededSources) != 0 {
			t.Errorf("unexpected result: %+v", res)
		}
	})

	t.Run("unavailable plus failing sources reports all failures and zero succeeded", func(t *testing.T) {
		errA := errors.New("flatpak failed")
		errB := errors.New("plugin failed")
		res, err := (audit.Runner{Workers: 2}).Run(t.Context(), []source.Source{
			fakeSource{name: "nvm", err: source.ErrUnavailable},
			fakeSource{name: "flatpak", err: errA},
			fakeSource{name: "cargo", err: errB},
		})
		if err != nil {
			t.Fatalf("Run() error: %v", err)
		}
		if res.Succeeded != 0 {
			t.Errorf("Succeeded = %d, want 0", res.Succeeded)
		}
		if len(res.SourceErrors) != 2 {
			t.Fatalf("SourceErrors = %+v, want 2 errors", res.SourceErrors)
		}
		if res.SourceErrors[0].Source != "flatpak" || res.SourceErrors[1].Source != "cargo" {
			t.Errorf("SourceErrors = %+v, want flatpak and cargo", res.SourceErrors)
		}
	})
}

func TestEvaluateSuppressesBaselineMatchesUnlessIncludeAll(t *testing.T) {
	b := baseline.New(time.Now(), "0.1.0", []string{"path", "nvm"}, []model.Entry{
		{Source: "path", ID: "/usr/bin/ls", Name: "ls", Path: "/usr/bin/ls"},
		{Source: "nvm", ID: "/home/u/.nvm/v22/bin/node", Name: "node", Path: "/home/u/.nvm/v22/bin/node"},
	})

	entries := []model.AuditEntry{
		{Entry: model.Entry{Source: "nvm", ID: "/home/u/.nvm/v22/bin/node", Name: "node"}},
		{Entry: model.Entry{Source: "path", ID: "/usr/bin/ls", Name: "ls"}},
		{Entry: model.Entry{Source: "path", ID: "/usr/local/bin/rg", Name: "rg"}},
		// Same ID under a different Source must NOT be suppressed.
		{Entry: model.Entry{Source: "path", ID: "/home/u/.nvm/v22/bin/node", Name: "node"}},
	}

	diffed := audit.Evaluate(entries, b, nil, false)
	if len(diffed) != 2 {
		t.Fatalf("len(diffed) = %d (%+v), want 2", len(diffed), diffed)
	}
	if diffed[0].ID != "/usr/local/bin/rg" || diffed[1].Source != "path" || diffed[1].ID != "/home/u/.nvm/v22/bin/node" {
		t.Errorf("unexpected diffed entries: %+v", diffed)
	}

	all := audit.Evaluate(entries, b, nil, true)
	if len(all) != len(entries) {
		t.Errorf("Evaluate(includeAll=true) len = %d, want %d", len(all), len(entries))
	}

	noBase := audit.Evaluate(entries, nil, nil, false)
	if len(noBase) != len(entries) {
		t.Errorf("Evaluate(nil) len = %d, want %d", len(noBase), len(entries))
	}
}

func TestEvaluateAppliesSpec63PrecedenceAndExemptFlag(t *testing.T) {
	b := baseline.New(time.Now(), "0.1.0", []string{"path", "nvm", "flatpak"}, []model.Entry{
		{Source: "path", ID: "/usr/bin/ls", Name: "ls", Path: "/usr/bin/ls"},
		{Source: "path", ID: "/home/u/.local/bin/fd", Name: "fd", Path: "/home/u/.local/bin/fd"},
		{Source: "path", ID: "/home/u/.local/bin/noisy/spam", Name: "spam", Path: "/home/u/.local/bin/noisy/spam"},
		{Source: "nvm", ID: "/home/u/.nvm/v20/bin/node", Name: "node", Path: "/home/u/.nvm/v20/bin/node"},
		{Source: "nvm", ID: "/home/u/.nvm/v22/bin/node", Name: "node", Path: "/home/u/.nvm/v22/bin/node"},
		{Source: "flatpak", ID: "user/org.mozilla.firefox/x86_64/stable", Name: "org.mozilla.firefox"},
	})

	rules, err := filter.New(filter.Options{
		ConfigExemptPaths:  []string{"/home/u/.local/bin"},
		ConfigIgnoredPaths: []string{"/home/u/.local/bin/noisy", "/home/u/.nvm/v20/bin", "/opt/ignored"},
		ExemptSources:      []string{"nvm", "flatpak"},
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	discovered := []model.AuditEntry{
		{Entry: model.Entry{Source: "flatpak", ID: "user/org.mozilla.firefox/x86_64/stable", Name: "org.mozilla.firefox"}},
		{Entry: model.Entry{Source: "nvm", ID: "/home/u/.nvm/v20/bin/node", Name: "node", Path: "/home/u/.nvm/v20/bin/node"}},
		{Entry: model.Entry{Source: "nvm", ID: "/home/u/.nvm/v22/bin/node", Name: "node", Path: "/home/u/.nvm/v22/bin/node"}},
		{Entry: model.Entry{Source: "path", ID: "/home/u/.local/bin/fd", Name: "fd", Path: "/home/u/.local/bin/fd"}},
		{Entry: model.Entry{Source: "path", ID: "/home/u/.local/bin/newexempt", Name: "newexempt", Path: "/home/u/.local/bin/newexempt"}},
		{Entry: model.Entry{Source: "path", ID: "/home/u/.local/bin/noisy/spam", Name: "spam", Path: "/home/u/.local/bin/noisy/spam"}},
		{Entry: model.Entry{Source: "path", ID: "/opt/ignored/tool", Name: "tool", Path: "/opt/ignored/tool"}},
		{Entry: model.Entry{Source: "path", ID: "/usr/bin/ls", Name: "ls", Path: "/usr/bin/ls"}},
		{Entry: model.Entry{Source: "path", ID: "/usr/local/bin/rg", Name: "rg", Path: "/usr/local/bin/rg"}},
	}

	got := audit.Evaluate(discovered, b, rules, false)
	type wantItem struct {
		source string
		id     string
		exempt bool
	}
	want := []wantItem{
		{source: "flatpak", id: "user/org.mozilla.firefox/x86_64/stable", exempt: true},
		{source: "nvm", id: "/home/u/.nvm/v22/bin/node", exempt: true},
		{source: "path", id: "/home/u/.local/bin/fd", exempt: true},
		// Newly added entry under an Exempt Path is not in Baseline, so Exempt=false.
		{source: "path", id: "/home/u/.local/bin/newexempt", exempt: false},
		{source: "path", id: "/usr/local/bin/rg", exempt: false},
	}

	if len(got) != len(want) {
		t.Fatalf("Evaluate() len = %d (%+v), want %d (%+v)", len(got), got, len(want), want)
	}
	for i := range want {
		if got[i].Source != want[i].source || got[i].ID != want[i].id || got[i].Exempt != want[i].exempt {
			t.Errorf("got[%d] = (%q, %q, exempt=%v), want (%q, %q, exempt=%v)",
				i, got[i].Source, got[i].ID, got[i].Exempt, want[i].source, want[i].id, want[i].exempt)
		}
	}

	// With includeAll=true, all non-ignored entries are returned with Exempt=false.
	all := audit.Evaluate(discovered, b, rules, true)
	if len(all) != 6 {
		t.Fatalf("Evaluate(includeAll=true) len = %d, want 6 (ignored entries excluded)", len(all))
	}
	for _, ae := range all {
		if ae.Exempt {
			t.Errorf("Evaluate(includeAll=true) set Exempt=true on %q", ae.ID)
		}
	}

	// With nil baseline, all non-ignored entries are returned with Exempt=false.
	noBase := audit.Evaluate(discovered, nil, rules, false)
	if len(noBase) != 6 {
		t.Fatalf("Evaluate(nil baseline) len = %d, want 6", len(noBase))
	}
	for _, ae := range noBase {
		if ae.Exempt {
			t.Errorf("Evaluate(nil baseline) set Exempt=true on %q", ae.ID)
		}
	}
}

func TestFilterIgnoredKeepsExemptAndDropsIgnored(t *testing.T) {
	rules, err := filter.New(filter.Options{
		ConfigExemptPaths:  []string{"/home/u/.local/bin"},
		ConfigIgnoredPaths: []string{"/home/u/.local/bin/noisy", "/usr/sbin"},
	})
	if err != nil {
		t.Fatalf("filter.New() error: %v", err)
	}

	entries := []model.Entry{
		{Source: "path", ID: "/home/u/.local/bin/fd", Name: "fd", Path: "/home/u/.local/bin/fd"},
		{Source: "path", ID: "/home/u/.local/bin/noisy/spam", Name: "spam", Path: "/home/u/.local/bin/noisy/spam"},
		{Source: "path", ID: "/usr/sbin/ip", Name: "ip", Path: "/usr/sbin/ip"},
		{Source: "flatpak", ID: "user/app/x86_64/stable", Name: "app"},
	}

	got := audit.FilterIgnored(entries, rules)
	if len(got) != 2 {
		t.Fatalf("FilterIgnored() len = %d (%+v), want 2", len(got), got)
	}
	if got[0].ID != "/home/u/.local/bin/fd" || got[1].ID != "user/app/x86_64/stable" {
		t.Errorf("FilterIgnored() = %+v, want fd and flatpak app", got)
	}
}
