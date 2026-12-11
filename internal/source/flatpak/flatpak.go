// Package flatpak implements Crumb's built-in flatpak Source.
package flatpak

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/source"
)

const (
	sourceName              = "flatpak"
	flatpakColumns          = "application,arch,branch,origin,installation,name,version,size"
	defaultSystemDir        = "/var/lib/flatpak"
	defaultInstallationsDir = "/etc/flatpak/installations.d"
)

// Options configures the built-in flatpak Source.
type Options struct {
	PathEnv          string
	Timeout          time.Duration
	SystemDir        string
	UserDir          string
	XDGDataHome      string
	HomeDir          string
	InstallationsDir string
}

// Source discovers installed Flatpak applications via `flatpak list --app`.
type Source struct {
	opts Options
}

var (
	_ source.Source    = (*Source)(nil)
	_ source.PathOwner = (*Source)(nil)
)

// New constructs a flatpak Source with the given options.
func New(opts Options) *Source {
	return &Source{opts: opts}
}

// Name returns "flatpak".
func (s *Source) Name() string {
	return sourceName
}

// OwnedPaths returns Flatpak exports/bin directories across system, user, and
// custom installations so $PATH skips them when flatpak is enabled.
func (s *Source) OwnedPaths() []string {
	var paths []string
	seen := make(map[string]struct{})
	addDir := func(base string) {
		if base == "" {
			return
		}
		exp := filepath.Join(filepath.Clean(base), "exports", "bin")
		if _, ok := seen[exp]; ok {
			return
		}
		seen[exp] = struct{}{}
		paths = append(paths, exp)
	}

	addDir(s.resolveSystemDir())
	addDir(s.resolveUserDir())
	for _, base := range readInstallationsDir(s.resolveInstallationsDir()) {
		addDir(base)
	}
	return paths
}

func (s *Source) resolveSystemDir() string {
	if v := strings.TrimSpace(s.opts.SystemDir); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("FLATPAK_SYSTEM_DIR")); v != "" {
		return v
	}
	return defaultSystemDir
}

func (s *Source) resolveUserDir() string {
	if v := strings.TrimSpace(s.opts.UserDir); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("FLATPAK_USER_DIR")); v != "" {
		return v
	}
	xdg := strings.TrimSpace(s.opts.XDGDataHome)
	if xdg == "" {
		xdg = strings.TrimSpace(os.Getenv("XDG_DATA_HOME"))
	}
	if xdg != "" && filepath.IsAbs(xdg) {
		return filepath.Join(filepath.Clean(xdg), "flatpak")
	}
	home := resolveHomeDir(s.opts.HomeDir)
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".local", "share", "flatpak")
}

func (s *Source) resolveInstallationsDir() string {
	if v := strings.TrimSpace(s.opts.InstallationsDir); v != "" {
		return v
	}
	return defaultInstallationsDir
}

func resolveHomeDir(override string) string {
	if v := strings.TrimSpace(override); v != "" {
		return filepath.Clean(v)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		return filepath.Clean(home)
	}
	if u, err := user.Current(); err == nil && u.HomeDir != "" {
		return filepath.Clean(u.HomeDir)
	}
	return ""
}

func readInstallationsDir(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	var paths []string
	for _, de := range entries {
		if de.IsDir() || !strings.HasSuffix(de.Name(), ".conf") {
			continue
		}
		paths = append(paths, parseInstallationConf(filepath.Join(dir, de.Name()))...)
	}
	return paths
}

func parseInstallationConf(path string) []string {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }() // safe: read-only config file cleanup

	var paths []string
	inInstallation := false
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.TrimSpace(line[1 : len(line)-1])
			inInstallation = strings.HasPrefix(section, "Installation ")
			continue
		}
		if !inInstallation {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if strings.TrimSpace(key) != "Path" {
			continue
		}
		p := strings.TrimSpace(val)
		if p != "" && filepath.IsAbs(p) {
			paths = append(paths, filepath.Clean(p))
		}
	}
	return paths
}

// Discover runs `flatpak list --app` and parses installed application Entries.
func (s *Source) Discover(ctx context.Context) ([]model.Entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	binPath, err := s.lookPath()
	if err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return nil, source.ErrUnavailable
		}
		return nil, err
	}

	var entries []model.Entry
	seen := make(map[string]struct{})
	lineNum := 0

	err = source.RunCommand(ctx, source.CommandOptions{
		Binary:  binPath,
		Args:    []string{"list", "--app", "--columns=" + flatpakColumns},
		Env:     withEnvVar(os.Environ(), "LC_ALL", "C"),
		Timeout: s.opts.Timeout,
		OnLine: func(line string) error {
			lineNum++
			entry, ok, parseErr := parseLine(line, lineNum)
			if parseErr != nil {
				return parseErr
			}
			if !ok {
				return nil
			}
			if _, dup := seen[entry.ID]; dup {
				return nil
			}
			seen[entry.ID] = struct{}{}
			entries = append(entries, entry)
			return nil
		},
	})
	if err != nil {
		return nil, err
	}

	return entries, nil
}

func (s *Source) lookPath() (string, error) {
	if s.opts.PathEnv == "" {
		return exec.LookPath("flatpak")
	}
	for _, dir := range filepath.SplitList(s.opts.PathEnv) {
		if dir == "" {
			continue
		}
		candidate := filepath.Join(dir, "flatpak")
		info, err := os.Stat(candidate)
		if err != nil {
			continue
		}
		if info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", &exec.Error{Name: "flatpak", Err: exec.ErrNotFound}
}

func parseLine(line string, lineNum int) (model.Entry, bool, error) {
	if strings.TrimSpace(line) == "" {
		return model.Entry{}, false, nil
	}
	fields := strings.Split(line, "\t")
	if len(fields) != 8 {
		return model.Entry{}, false, fmt.Errorf("parse flatpak output line %d: expected 8 tab-separated columns, got %d", lineNum, len(fields))
	}

	app := strings.TrimSpace(fields[0])
	arch := strings.TrimSpace(fields[1])
	branch := strings.TrimSpace(fields[2])
	origin := strings.TrimSpace(fields[3])
	installation := strings.TrimSpace(fields[4])
	displayName := strings.TrimSpace(fields[5])
	version := strings.TrimSpace(fields[6])
	sizeStr := strings.TrimSpace(fields[7])

	if app == "" || arch == "" || branch == "" || installation == "" {
		return model.Entry{}, false, fmt.Errorf("parse flatpak output line %d: missing required column", lineNum)
	}

	return model.Entry{
		Source: sourceName,
		ID:     installation + "/" + app + "/" + arch + "/" + branch,
		Name:   app,
		Size:   parseSize(sizeStr),
		Metadata: map[string]string{
			"installation": installation,
			"arch":         arch,
			"branch":       branch,
			"origin":       origin,
			"version":      version,
			"display_name": displayName,
		},
	}, true, nil
}

var sizeUnits = map[string]float64{
	"":      1,
	"b":     1,
	"byte":  1,
	"bytes": 1,
	"kb":    1e3,
	"mb":    1e6,
	"gb":    1e9,
	"tb":    1e12,
	"pb":    1e15,
	"kib":   1024,
	"mib":   1024 * 1024,
	"gib":   1024 * 1024 * 1024,
	"tib":   1024 * 1024 * 1024 * 1024,
	"pib":   1024 * 1024 * 1024 * 1024 * 1024,
}

func parseSize(raw string) *int64 {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}

	i := 0
	for i < len(s) && ((s[i] >= '0' && s[i] <= '9') || s[i] == '.') {
		i++
	}
	if i == 0 {
		return nil
	}

	val, err := strconv.ParseFloat(s[:i], 64)
	if err != nil || math.IsNaN(val) || math.IsInf(val, 0) || val < 0 {
		return nil
	}

	unit := strings.ToLower(strings.TrimSpace(s[i:]))
	mult, ok := sizeUnits[unit]
	if !ok {
		return nil
	}

	scaled := math.Round(val * mult)
	if scaled < 0 || scaled > float64(math.MaxInt64) {
		return nil
	}
	n := int64(scaled)
	return &n
}

func withEnvVar(env []string, key, value string) []string {
	prefix := key + "="
	out := make([]string, 0, len(env)+1)
	replaced := false
	for _, entry := range env {
		if strings.HasPrefix(entry, prefix) {
			if !replaced {
				out = append(out, prefix+value)
				replaced = true
			}
			continue
		}
		out = append(out, entry)
	}
	if !replaced {
		out = append(out, prefix+value)
	}
	return out
}
