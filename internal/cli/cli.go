// Package cli implements Crumb's command-line parsing, wiring, and exit dispatch.
package cli

import (
	"bufio"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/adystag/crumb/internal/audit"
	"github.com/adystag/crumb/internal/baseline"
	"github.com/adystag/crumb/internal/config"
	"github.com/adystag/crumb/internal/filter"
	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/output"
	"github.com/adystag/crumb/internal/source"
	"github.com/adystag/crumb/internal/source/flatpak"
	"github.com/adystag/crumb/internal/source/nvm"
	"github.com/adystag/crumb/internal/source/pathsrc"
	"github.com/adystag/crumb/internal/source/plugin"
)

// Version is Crumb's reported version string.
var Version = "0.1.0"

const noBaselineNotice = "crumb: no baseline found; listing all discovered entries (run 'crumb init' to create one)"

// SignalError wraps an OS signal used as a context cancellation cause.
type SignalError struct {
	Signal os.Signal
}

// NewSignalError creates a SignalError for the given signal.
func NewSignalError(sig os.Signal) error {
	return &SignalError{Signal: sig}
}

func (e *SignalError) Error() string {
	return fmt.Sprintf("interrupted by signal %v", e.Signal)
}

// ExitCodeForContext returns 130 for SIGINT, 143 for SIGTERM, or 1 for other cancellations.
func ExitCodeForContext(ctx context.Context) int {
	var sigErr *SignalError
	if errors.As(context.Cause(ctx), &sigErr) {
		switch sigErr.Signal {
		case syscall.SIGINT:
			return 130
		case syscall.SIGTERM:
			return 143
		}
	}
	return 1
}

// Options configures CLI execution; zero fields fall back to process defaults.
type Options struct {
	Stdout     io.Writer
	Stderr     io.Writer
	PathEnv    string
	SoftNofile uint64
	GOMAXPROCS int
	Now        func() time.Time
	Sources    []source.Source
}

type intOpt struct {
	set bool
	val int
}

func (o *intOpt) String() string {
	if !o.set {
		return ""
	}
	return strconv.Itoa(o.val)
}

func (o *intOpt) Set(s string) error {
	v, err := strconv.Atoi(s)
	if err != nil {
		return fmt.Errorf("invalid integer %q", s)
	}
	o.val = v
	o.set = true
	return nil
}

type stringOpt struct {
	set bool
	val string
}

func (o *stringOpt) String() string {
	return o.val
}

func (o *stringOpt) Set(s string) error {
	o.val = s
	o.set = true
	return nil
}

type stringSliceOpt []string

func (s *stringSliceOpt) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceOpt) Set(v string) error {
	if strings.TrimSpace(v) == "" {
		return errors.New("value must not be empty")
	}
	*s = append(*s, v)
	return nil
}

type globalFlags struct {
	config      stringOpt
	baseline    stringOpt
	concurrency intOpt
	verbose     bool
}

func newFlagSet(name string) *flag.FlagSet {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.Usage = func() {}
	return fs
}

func registerGlobalFlags(fs *flag.FlagSet, g *globalFlags) {
	fs.Var(&g.config, "config", "config file path")
	fs.Var(&g.baseline, "baseline", "baseline file path")
	fs.Var(&g.concurrency, "concurrency", "worker pool limit")
	fs.Var(&g.concurrency, "j", "worker pool limit")
	fs.BoolVar(&g.verbose, "verbose", false, "enable verbose diagnostics")
	fs.BoolVar(&g.verbose, "v", false, "enable verbose diagnostics")
}

// Run executes the Crumb CLI and returns the process exit code.
func Run(ctx context.Context, args []string, opts Options) int {
	stdout := opts.Stdout
	if stdout == nil {
		stdout = os.Stdout
	}
	stderr := opts.Stderr
	if stderr == nil {
		stderr = os.Stderr
	}

	var stderrMu sync.Mutex
	errLine := func(msg string) {
		stderrMu.Lock()
		_, _ = fmt.Fprintln(stderr, msg) // safe: best-effort stderr diagnostic
		stderrMu.Unlock()
	}

	var g globalFlags
	var showVersion bool
	var showAll bool
	var jsonOut bool
	var plainOut bool
	var exemptPaths stringSliceOpt
	var ignorePaths stringSliceOpt
	var sourceFilter stringSliceOpt

	fs := newFlagSet("crumb")
	registerGlobalFlags(fs, &g)
	fs.BoolVar(&jsonOut, "json", false, "emit audit results as JSON")
	fs.BoolVar(&plainOut, "plain", false, "emit one path or ID per line")
	fs.BoolVar(&showVersion, "version", false, "print version")
	fs.BoolVar(&showAll, "all", false, "list all discovered entries even if present in baseline")
	fs.BoolVar(&showAll, "a", false, "list all discovered entries even if present in baseline")
	fs.Var(&exemptPaths, "exempt-path", "always list entries under path even if in baseline")
	fs.Var(&ignorePaths, "ignore-path", "never scan or list entries under path")
	fs.Var(&sourceFilter, "source", "filter audit to named source")
	fs.Var(&sourceFilter, "s", "filter audit to named source")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout)
			return 0
		}
		errLine(fmt.Sprintf("crumb: %v", err))
		return 1
	}

	if jsonOut && plainOut {
		errLine("crumb: --json and --plain cannot be used together")
		return 1
	}

	if showVersion {
		if _, err := fmt.Fprintf(stdout, "crumb %s\n", Version); err != nil {
			errLine(fmt.Sprintf("crumb: write output: %v", err))
			return 1
		}
		return 0
	}

	rest := fs.Args()
	if len(rest) > 0 {
		if showAll {
			errLine(fmt.Sprintf("crumb: --all cannot be used with subcommand %q", rest[0]))
			return 1
		}
		if plainOut {
			errLine(fmt.Sprintf("crumb: --plain cannot be used with subcommand %q", rest[0]))
			return 1
		}
		if jsonOut && rest[0] != "sources" && rest[0] != "status" {
			errLine(fmt.Sprintf("crumb: --json cannot be used with subcommand %q", rest[0]))
			return 1
		}
		if len(exemptPaths) > 0 {
			errLine(fmt.Sprintf("crumb: --exempt-path cannot be used with subcommand %q", rest[0]))
			return 1
		}
		if len(sourceFilter) > 0 {
			errLine(fmt.Sprintf("crumb: --source cannot be used with subcommand %q", rest[0]))
			return 1
		}
		switch rest[0] {
		case "version":
			if len(ignorePaths) > 0 {
				errLine("crumb: --ignore-path cannot be used with subcommand \"version\"")
				return 1
			}
			if len(rest) > 1 {
				for _, a := range rest[1:] {
					if a == "-h" || a == "--help" {
						printUsage(stdout)
						return 0
					}
				}
				errLine(fmt.Sprintf("crumb: unexpected arguments to version: %v", rest[1:]))
				return 1
			}
			if _, err := fmt.Fprintf(stdout, "crumb %s\n", Version); err != nil {
				errLine(fmt.Sprintf("crumb version: write output: %v", err))
				return 1
			}
			return 0
		case "init":
			return runInit(ctx, rest[1:], &g, ignorePaths, opts, stdout, errLine)
		case "status":
			if len(ignorePaths) > 0 {
				errLine("crumb: --ignore-path cannot be used with subcommand \"status\"")
				return 1
			}
			return runStatus(ctx, rest[1:], jsonOut, &g, stdout, errLine)
		case "sources":
			if len(ignorePaths) > 0 {
				errLine("crumb: --ignore-path cannot be used with subcommand \"sources\"")
				return 1
			}
			return runSources(ctx, rest[1:], jsonOut, &g, stdout, errLine)
		default:
			errLine(fmt.Sprintf("crumb: unknown command %q (run 'crumb --help' for usage)", rest[0]))
			return 1
		}
	}

	return runAudit(ctx, auditRequest{
		showAll:      showAll,
		jsonOut:      jsonOut,
		plainOut:     plainOut,
		exemptPaths:  exemptPaths,
		ignorePaths:  ignorePaths,
		sourceFilter: sourceFilter,
		global:       &g,
		opts:         opts,
		stdout:       stdout,
		errLine:      errLine,
	})
}

type auditRequest struct {
	showAll      bool
	jsonOut      bool
	plainOut     bool
	exemptPaths  []string
	ignorePaths  []string
	sourceFilter []string
	global       *globalFlags
	opts         Options
	stdout       io.Writer
	errLine      func(string)
}

func runAudit(ctx context.Context, req auditRequest) int {
	if ctx.Err() != nil {
		return ExitCodeForContext(ctx)
	}

	cfg, ok := loadConfig(req.global, req.errLine)
	if !ok {
		return 1
	}

	selectedSources, err := validateSourceFilter(req.sourceFilter, cfg, req.opts)
	if err != nil {
		req.errLine(fmt.Sprintf("crumb: %v", err))
		return 1
	}

	rules, err := filter.New(filter.Options{
		ConfigExemptPaths:  cfg.ExemptPaths,
		ConfigIgnoredPaths: cfg.IgnoredPaths,
		CLIExemptPaths:     req.exemptPaths,
		CLIIgnoredPaths:    req.ignorePaths,
		ExemptSources:      cfg.ExemptSources,
	})
	if err != nil {
		req.errLine(fmt.Sprintf("crumb: %v", err))
		return 1
	}

	baselinePath, err := resolveBaselinePath(req.global)
	if err != nil {
		req.errLine(fmt.Sprintf("crumb: %v", err))
		return 1
	}

	base, err := baseline.Load(baselinePath)
	if err != nil && !errors.Is(err, baseline.ErrNotFound) {
		req.errLine(fmt.Sprintf("crumb: %v", err))
		return 1
	}
	var baseIdx audit.BaselineIndex
	if err == nil {
		baseIdx = base
	}

	workers, ok := resolveWorkers(req.global, cfg, req.opts, req.errLine)
	if !ok {
		return 1
	}

	sources := buildSources(workers, req.global.verbose, cfg, rules, selectedSources, req.opts, req.errLine)
	res, err := (audit.Runner{Workers: workers}).Run(ctx, sources)
	if err != nil {
		if ctx.Err() != nil {
			return ExitCodeForContext(ctx)
		}
		req.errLine(fmt.Sprintf("crumb: %v", err))
		return 1
	}

	if len(res.SourceErrors) > 0 {
		for _, se := range res.SourceErrors {
			req.errLine(fmt.Sprintf("crumb: source %s: %v", se.Source, se.Err))
		}
		if res.Succeeded == 0 {
			return 1
		}
	}

	if baseIdx == nil {
		req.errLine(noBaselineNotice)
	}
	entries := audit.Evaluate(res.Entries, baseIdx, rules, req.showAll)

	if err := writeAuditOutput(req.stdout, entries, req.jsonOut, req.plainOut); err != nil {
		req.errLine(fmt.Sprintf("crumb: write output: %v", err))
		return 1
	}

	if len(res.SourceErrors) > 0 {
		return 2
	}
	return 0
}

func runInit(
	ctx context.Context,
	args []string,
	g *globalFlags,
	ignorePaths stringSliceOpt,
	opts Options,
	stdout io.Writer,
	errLine func(string),
) int {
	var force bool
	fs := newFlagSet("crumb init")
	registerGlobalFlags(fs, g)
	fs.BoolVar(&force, "force", false, "overwrite existing baseline")
	fs.BoolVar(&force, "f", false, "overwrite existing baseline")
	fs.Var(&ignorePaths, "ignore-path", "never scan or record entries under path")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout)
			return 0
		}
		errLine(fmt.Sprintf("crumb init: %v", err))
		return 1
	}
	if len(fs.Args()) > 0 {
		errLine(fmt.Sprintf("crumb init: unexpected arguments: %v", fs.Args()))
		return 1
	}

	if ctx.Err() != nil {
		return ExitCodeForContext(ctx)
	}

	cfg, ok := loadConfig(g, errLine)
	if !ok {
		return 1
	}

	rules, err := filter.New(filter.Options{
		ConfigExemptPaths:  cfg.ExemptPaths,
		ConfigIgnoredPaths: cfg.IgnoredPaths,
		CLIIgnoredPaths:    ignorePaths,
		ExemptSources:      cfg.ExemptSources,
	})
	if err != nil {
		errLine(fmt.Sprintf("crumb init: %v", err))
		return 1
	}

	baselinePath, err := resolveBaselinePath(g)
	if err != nil {
		errLine(fmt.Sprintf("crumb init: %v", err))
		return 1
	}

	workers, ok := resolveWorkers(g, cfg, opts, errLine)
	if !ok {
		return 1
	}

	if !force {
		if _, err := os.Lstat(baselinePath); err == nil {
			if existing, loadErr := baseline.Load(baselinePath); loadErr == nil {
				errLine(fmt.Sprintf("crumb: baseline already exists at %s (created %s); pass --force to overwrite", baselinePath, existing.CreatedAt.UTC().Format(time.RFC3339)))
			} else {
				errLine(fmt.Sprintf("crumb: baseline already exists at %s (%v); pass --force to overwrite", baselinePath, loadErr))
			}
			return 1
		} else if !errors.Is(err, os.ErrNotExist) {
			errLine(fmt.Sprintf("crumb init: check baseline %s: %v", baselinePath, err))
			return 1
		}
	}

	sources := buildSources(workers, g.verbose, cfg, rules, nil, opts, errLine)
	res, err := (audit.Runner{Workers: workers}).Run(ctx, sources)
	if err != nil {
		if ctx.Err() != nil {
			return ExitCodeForContext(ctx)
		}
		errLine(fmt.Sprintf("crumb init: %v", err))
		return 1
	}

	if len(res.SourceErrors) > 0 {
		for _, se := range res.SourceErrors {
			errLine(fmt.Sprintf("crumb: source %s: %v", se.Source, se.Err))
		}
		return 1
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	entries := make([]model.Entry, len(res.Entries))
	for i, ae := range res.Entries {
		entries[i] = ae.Entry
	}
	entries = audit.FilterIgnored(entries, rules)

	b := baseline.New(nowFn(), Version, res.SucceededSources, entries)
	if err := baseline.Save(ctx, baselinePath, b); err != nil {
		if ctx.Err() != nil {
			return ExitCodeForContext(ctx)
		}
		errLine(fmt.Sprintf("crumb init: %v", err))
		return 1
	}

	if _, err := fmt.Fprintf(stdout, "Initialized baseline at %s (%d entries across %d sources)\n", baselinePath, len(b.Entries), len(b.Sources)); err != nil {
		errLine(fmt.Sprintf("crumb init: write output: %v", err))
		return 1
	}
	return 0
}

func runStatus(ctx context.Context, args []string, jsonOut bool, g *globalFlags, stdout io.Writer, errLine func(string)) int {
	fs := newFlagSet("crumb status")
	registerGlobalFlags(fs, g)
	fs.BoolVar(&jsonOut, "json", jsonOut, "emit baseline status as JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout)
			return 0
		}
		errLine(fmt.Sprintf("crumb status: %v", err))
		return 1
	}
	if len(fs.Args()) > 0 {
		errLine(fmt.Sprintf("crumb status: unexpected arguments: %v", fs.Args()))
		return 1
	}

	if ctx.Err() != nil {
		return ExitCodeForContext(ctx)
	}

	if _, ok := loadConfig(g, errLine); !ok {
		return 1
	}

	baselinePath, err := resolveBaselinePath(g)
	if err != nil {
		errLine(fmt.Sprintf("crumb status: %v", err))
		return 1
	}

	b, err := baseline.Load(baselinePath)
	if err != nil {
		if errors.Is(err, baseline.ErrNotFound) {
			var werr error
			if jsonOut {
				werr = output.WriteStatusJSON(stdout, baseline.Inspect(nil, baselinePath))
			} else {
				_, werr = fmt.Fprintf(stdout, "No baseline found at %s (run 'crumb init' to create one)\n", baselinePath)
			}
			if werr != nil {
				errLine(fmt.Sprintf("crumb status: write output: %v", werr))
				return 1
			}
			return 0
		}
		errLine(fmt.Sprintf("crumb status: %v", err))
		return 1
	}

	st := baseline.Inspect(b, baselinePath)
	var werr error
	if jsonOut {
		werr = output.WriteStatusJSON(stdout, st)
	} else {
		werr = writeStatus(stdout, st)
	}
	if werr != nil {
		errLine(fmt.Sprintf("crumb status: write output: %v", werr))
		return 1
	}
	return 0
}

func runSources(ctx context.Context, args []string, jsonOut bool, g *globalFlags, stdout io.Writer, errLine func(string)) int {
	fs := newFlagSet("crumb sources")
	registerGlobalFlags(fs, g)
	fs.BoolVar(&jsonOut, "json", jsonOut, "emit configured sources as JSON")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			printUsage(stdout)
			return 0
		}
		errLine(fmt.Sprintf("crumb sources: %v", err))
		return 1
	}
	if len(fs.Args()) > 0 {
		errLine(fmt.Sprintf("crumb sources: unexpected arguments: %v", fs.Args()))
		return 1
	}

	if ctx.Err() != nil {
		return ExitCodeForContext(ctx)
	}

	cfg, ok := loadConfig(g, errLine)
	if !ok {
		return 1
	}

	infos := collectSourceInfo(cfg)
	var err error
	if jsonOut {
		err = output.WriteSourcesJSON(stdout, infos)
	} else {
		err = output.WriteSourcesTable(stdout, infos)
	}
	if err != nil {
		errLine(fmt.Sprintf("crumb sources: write output: %v", err))
		return 1
	}
	return 0
}

func collectSourceInfo(cfg config.Config) []model.SourceInfo {
	exempt := make(map[string]struct{}, len(cfg.ExemptSources))
	for _, name := range cfg.ExemptSources {
		exempt[name] = struct{}{}
	}

	builtins := config.BuiltinSources()
	infos := make([]model.SourceInfo, 0, len(builtins)+len(cfg.Plugins))
	for _, name := range builtins {
		_, isExempt := exempt[name]
		infos = append(infos, model.SourceInfo{
			Name:    name,
			Type:    "builtin",
			Enabled: cfg.SourceEnabled(name),
			Exempt:  isExempt,
		})
	}
	for _, p := range cfg.Plugins {
		_, isExempt := exempt[p.Name]
		infos = append(infos, model.SourceInfo{
			Name:    p.Name,
			Type:    "plugin",
			Enabled: cfg.SourceEnabled(p.Name),
			Exempt:  isExempt,
			Timeout: p.Timeout,
			Command: slices.Clone(p.Command),
		})
	}
	slices.SortFunc(infos, func(a, b model.SourceInfo) int {
		return cmp.Compare(a.Name, b.Name)
	})
	return infos
}

func writeStatus(w io.Writer, st baseline.Status) error {
	bw := bufio.NewWriter(w)
	// safe: bufio.Writer retains the first write error and returns it from bw.Flush.
	_, _ = fmt.Fprintf(bw, "Baseline: %s\n", st.Path)
	_, _ = fmt.Fprintf(bw, "Created:  %s\n", st.CreatedAt.UTC().Format(time.RFC3339))
	_, _ = fmt.Fprintf(bw, "Version:  %s\n", st.CrumbVersion)
	_, _ = fmt.Fprintf(bw, "Schema:   %d\n", st.SchemaVersion)
	_, _ = fmt.Fprintf(bw, "Entries:  %d\n", st.TotalEntries)
	if len(st.Sources) == 0 {
		_, _ = fmt.Fprintln(bw, "Sources:  (none)")
	} else {
		_, _ = fmt.Fprintln(bw, "Sources:")
		maxW := 0
		for _, sc := range st.Sources {
			maxW = max(maxW, len(sc.Source))
		}
		for _, sc := range st.Sources {
			_, _ = fmt.Fprintf(bw, "  %-*s  %d\n", maxW, sc.Source, sc.Count)
		}
	}
	return bw.Flush()
}

func loadConfig(g *globalFlags, errLine func(string)) (config.Config, bool) {
	cfgPath, explicit, err := config.ResolvePath(config.PathOptions{
		FlagPath:      g.config.val,
		FlagSet:       g.config.set,
		EnvConfig:     os.Getenv("CRUMB_CONFIG"),
		XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"),
	})
	if err != nil {
		errLine(fmt.Sprintf("crumb: %v", err))
		return config.Config{}, false
	}
	cfg, err := config.Load(cfgPath, config.LoadOptions{Explicit: explicit})
	if err != nil {
		errLine(fmt.Sprintf("crumb: %v", err))
		return config.Config{}, false
	}
	return cfg, true
}

func validateSourceFilter(selected []string, cfg config.Config, opts Options) (map[string]struct{}, error) {
	if len(selected) == 0 {
		return nil, nil
	}
	known := make(map[string]struct{})
	for _, name := range cfg.KnownSources() {
		known[name] = struct{}{}
	}
	for _, src := range opts.Sources {
		if src != nil {
			known[src.Name()] = struct{}{}
		}
	}

	out := make(map[string]struct{}, len(selected))
	for _, name := range selected {
		if _, ok := known[name]; !ok {
			return nil, fmt.Errorf("unknown source %q", name)
		}
		out[name] = struct{}{}
	}
	return out, nil
}

func resolveBaselinePath(g *globalFlags) (string, error) {
	return baseline.ResolvePath(baseline.PathOptions{
		FlagPath:     g.baseline.val,
		FlagSet:      g.baseline.set,
		EnvBaseline:  os.Getenv("CRUMB_BASELINE"),
		XDGStateHome: os.Getenv("XDG_STATE_HOME"),
	})
}

func resolveWorkers(g *globalFlags, cfg config.Config, opts Options, errLine func(string)) (int, bool) {
	softNofile := opts.SoftNofile
	if softNofile == 0 {
		var err error
		softNofile, err = source.SoftNofile()
		if err != nil {
			errLine(fmt.Sprintf("crumb: %v", err))
			return 0, false
		}
	}

	gomaxprocs := opts.GOMAXPROCS
	if gomaxprocs <= 0 {
		gomaxprocs = runtime.GOMAXPROCS(0)
	}

	workers := source.DefaultWorkers(gomaxprocs, softNofile)
	if g.concurrency.set {
		clamped, err := source.ClampWorkers(g.concurrency.val, softNofile)
		if err != nil {
			errLine(fmt.Sprintf("crumb: %v", err))
			return 0, false
		}
		workers = clamped
	} else if cfg.Concurrency != nil {
		clamped, err := source.ClampWorkers(*cfg.Concurrency, softNofile)
		if err != nil {
			errLine(fmt.Sprintf("crumb: %v", err))
			return 0, false
		}
		workers = clamped
	}

	if g.verbose {
		errLine(fmt.Sprintf("crumb: workers=%d (gomaxprocs=%d, soft_nofile=%d)", workers, gomaxprocs, softNofile))
	}
	return workers, true
}

func buildSources(
	workers int,
	verbose bool,
	cfg config.Config,
	rules *filter.Matcher,
	selected map[string]struct{},
	opts Options,
	errLine func(string),
) []source.Source {
	var all []source.Source
	if opts.Sources != nil {
		all = opts.Sources
	} else {
		pathEnv := opts.PathEnv
		if pathEnv == "" {
			pathEnv = os.Getenv("PATH")
		}

		var verboseFn func(string)
		if verbose {
			verboseFn = func(msg string) { errLine("crumb: " + msg) }
		}

		var ignoreDir, ignorePath func(string) bool
		if rules != nil {
			ignoreDir = rules.ShouldSkipDir
			ignorePath = rules.IsIgnored
		}

		enricher := &source.Enricher{}
		nvmSrc := nvm.New(nvm.Options{
			NVMDir:        os.Getenv("NVM_DIR"),
			XDGConfigHome: os.Getenv("XDG_CONFIG_HOME"),
			HomeDir:       os.Getenv("HOME"),
			Workers:       workers,
			IgnoreDir:     ignoreDir,
			IgnorePath:    ignorePath,
			Enricher:      enricher,
			Warn:          errLine,
			Verbose:       verboseFn,
		})
		flatpakSrc := flatpak.New(flatpak.Options{
			PathEnv: pathEnv,
		})

		specialized := make([]source.Source, 0, 2+len(cfg.Plugins))
		specialized = append(specialized, nvmSrc, flatpakSrc)
		for _, p := range cfg.Plugins {
			timeout, err := time.ParseDuration(p.Timeout)
			if err != nil || timeout <= 0 {
				timeout = plugin.DefaultTimeout
			}
			specialized = append(specialized, plugin.New(plugin.Options{
				Name:       p.Name,
				Command:    p.Command,
				Timeout:    timeout,
				IgnorePath: ignorePath,
				Enricher:   enricher,
				Warn:       errLine,
				Verbose:    verboseFn,
			}))
		}
		var ownedPaths []string
		for _, src := range specialized {
			if !cfg.SourceEnabled(src.Name()) {
				continue
			}
			if owner, ok := src.(source.PathOwner); ok {
				ownedPaths = append(ownedPaths, owner.OwnedPaths()...)
			}
		}

		pathSrc := pathsrc.New(pathsrc.Options{
			PathEnv:    pathEnv,
			Workers:    workers,
			OwnedPaths: ownedPaths,
			IgnoreDir:  ignoreDir,
			IgnorePath: ignorePath,
			Enricher:   enricher,
			Warn:       errLine,
			Verbose:    verboseFn,
		})

		all = append([]source.Source{pathSrc}, specialized...)
	}

	filtered := make([]source.Source, 0, len(all))
	for _, src := range all {
		if src == nil {
			continue
		}
		name := src.Name()
		if !cfg.SourceEnabled(name) {
			continue
		}
		if selected != nil {
			if _, ok := selected[name]; !ok {
				continue
			}
		}
		filtered = append(filtered, src)
	}
	return filtered
}

func writeAuditOutput(w io.Writer, entries []model.AuditEntry, jsonOut, plainOut bool) error {
	switch {
	case jsonOut:
		return output.WriteJSON(w, entries)
	case plainOut:
		return output.WritePlain(w, entries)
	default:
		return output.WriteTable(w, entries, output.TableOptions{})
	}
}

func printUsage(w io.Writer) {
	// safe: best-effort usage text output on help request.
	_, _ = fmt.Fprint(w, `Usage:
  crumb [flags]
  crumb init [flags]
  crumb status [flags]
  crumb sources [flags]
  crumb version

Audit Flags:
  -a, --all                List all discovered entries even if present in baseline
      --exempt-path <path> Always list entries under path even if in baseline (repeatable)
      --ignore-path <path> Never scan or list entries under path (repeatable)
  -s, --source <name>      Filter audit to named source (repeatable)
      --json               Emit results as a JSON array
      --plain              Emit one path (or ID) per line

Init Flags:
  -f, --force              Overwrite an existing baseline file
      --ignore-path <path> Never scan or record entries under path (repeatable)

Status Flags:
      --json               Emit baseline status as JSON

Sources Flags:
      --json               Emit configured sources as a JSON array

Global Flags:
      --config <path>      Override config file path
      --baseline <path>    Override baseline file path
  -j, --concurrency <n>    Worker pool cap (default derived from GOMAXPROCS and RLIMIT_NOFILE)
  -v, --verbose            Print diagnostic details to stderr
      --version            Print Crumb version
  -h, --help               Show this help message
`)
}
