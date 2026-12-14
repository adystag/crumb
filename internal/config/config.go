package config

import (
	"bytes"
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
)

// ErrNotFound indicates no configuration file exists at an explicit path.
var ErrNotFound = errors.New("config file not found")

var builtinSources = []string{"path", "nvm", "flatpak"}

// BuiltinSources returns the sorted list of built-in Source names.
func BuiltinSources() []string {
	out := slices.Clone(builtinSources)
	slices.Sort(out)
	return out
}

// IsBuiltinSource reports whether name is a reserved built-in Source name.
func IsBuiltinSource(name string) bool {
	return slices.Contains(builtinSources, name)
}

// IsSpecializedBuiltinSource reports whether name is a specialized built-in Source
// that is reported live rather than snapshotted in the Baseline.
func IsSpecializedBuiltinSource(name string) bool {
	return name == "nvm" || name == "flatpak"
}

// SourceConfig configures a built-in Source toggle.
type SourceConfig struct {
	Enabled *bool `json:"enabled"`
}

// PluginConfig declares an external NDJSON Source plugin.
type PluginConfig struct {
	Name    string   `json:"name"`
	Command []string `json:"command"`
	Timeout string   `json:"timeout"`
	Enabled *bool    `json:"enabled"`
}

// Config holds Crumb's parsed configuration.
type Config struct {
	Concurrency   *int                    `json:"concurrency"`
	ExemptPaths   []string                `json:"exempt_paths"`
	ExemptSources []string                `json:"exempt_sources"`
	Sources       map[string]SourceConfig `json:"sources"`
	Plugins       []PluginConfig          `json:"plugins"`
}

// Default returns Crumb's default configuration when no default config file exists.
func Default() Config {
	return Config{}
}

// SourceEnabled reports whether the named built-in or plugin Source is enabled.
func (c Config) SourceEnabled(name string) bool {
	if sc, ok := c.Sources[name]; ok {
		if sc.Enabled != nil {
			return *sc.Enabled
		}
		return true
	}
	for _, p := range c.Plugins {
		if p.Name == name {
			if p.Enabled != nil {
				return *p.Enabled
			}
			return true
		}
	}
	return true
}

// KnownSources returns all known Source names (built-ins plus configured plugins).
func (c Config) KnownSources() []string {
	names := slices.Clone(builtinSources)
	for _, p := range c.Plugins {
		if p.Name != "" && !slices.Contains(names, p.Name) {
			names = append(names, p.Name)
		}
	}
	slices.Sort(names)
	return names
}

// PathOptions configures config file path resolution precedence.
type PathOptions struct {
	FlagPath      string
	FlagSet       bool
	EnvConfig     string
	XDGConfigHome string
	HomeDir       string
}

// ResolvePath resolves the config file path following:
// --config > CRUMB_CONFIG > $XDG_CONFIG_HOME/crumb/config.jsonc > ~/.config/crumb/config.jsonc.
// The boolean return indicates whether the path came from an explicit override (--config or CRUMB_CONFIG).
func ResolvePath(opts PathOptions) (string, bool, error) {
	if opts.FlagSet {
		p := strings.TrimSpace(opts.FlagPath)
		if p == "" {
			return "", true, errors.New("config path must not be empty")
		}
		expanded, err := expandHome(p, opts.HomeDir)
		return expanded, true, err
	}

	if env := strings.TrimSpace(opts.EnvConfig); env != "" {
		expanded, err := expandHome(env, opts.HomeDir)
		return expanded, true, err
	}

	if xdg := strings.TrimSpace(opts.XDGConfigHome); xdg != "" {
		expanded, err := expandHome(xdg, opts.HomeDir)
		if err != nil {
			return "", false, err
		}
		if filepath.IsAbs(expanded) {
			return filepath.Join(expanded, "crumb", "config.jsonc"), false, nil
		}
	}

	home, err := resolveHomeDir(opts.HomeDir)
	if err != nil {
		return "", false, fmt.Errorf("resolve home directory for config: %w", err)
	}
	return filepath.Join(home, ".config", "crumb", "config.jsonc"), false, nil
}

// LoadOptions configures how Load handles missing files and home expansion.
type LoadOptions struct {
	Explicit bool
	HomeDir  string
}

// Load reads, strips JSONC comments/trailing commas, strictly decodes, and validates
// the configuration file at path. If opts.Explicit is false and the file does not exist,
// Load returns Default(), nil.
func Load(path string, opts LoadOptions) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if !opts.Explicit {
				return Default(), nil
			}
			return Config{}, fmt.Errorf("%w: %s", ErrNotFound, path)
		}
		return Config{}, fmt.Errorf("read config %s: %w", path, err)
	}

	stripped, err := StripJSONC(raw)
	if err != nil {
		return Config{}, fmt.Errorf("%w: %s: %v", ErrInvalid, path, err)
	}

	trimmed := bytes.TrimSpace(stripped)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Config{}, fmt.Errorf("%w: %s: expected JSON object", ErrInvalid, path)
	}

	var cfg Config
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("%w: %s: %v", ErrInvalid, path, err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("%w: %s: trailing data after JSON object", ErrInvalid, path)
	}

	if err := validateAndNormalize(&cfg, opts.HomeDir); err != nil {
		return Config{}, fmt.Errorf("%w: %s: %w", ErrInvalid, path, err)
	}
	return cfg, nil
}

func validateAndNormalize(cfg *Config, homeDir string) error {
	if cfg.Concurrency != nil && *cfg.Concurrency <= 0 {
		return fmt.Errorf("concurrency must be >= 1, got %d", *cfg.Concurrency)
	}

	for _, p := range cfg.ExemptPaths {
		if err := validateConfigPath(p, "exempt_paths", homeDir); err != nil {
			return err
		}
	}

	for name := range cfg.Sources {
		if !IsBuiltinSource(name) {
			return fmt.Errorf("unknown built-in source %q in sources", name)
		}
	}

	pluginNames := make(map[string]struct{}, len(cfg.Plugins))
	for i := range cfg.Plugins {
		p := &cfg.Plugins[i]
		if strings.TrimSpace(p.Name) == "" {
			return fmt.Errorf("plugins[%d].name must not be empty", i)
		}
		if IsBuiltinSource(p.Name) {
			return fmt.Errorf("plugins[%d].name %q reuses built-in source name", i, p.Name)
		}
		if _, dup := pluginNames[p.Name]; dup {
			return fmt.Errorf("duplicate plugin name %q", p.Name)
		}
		pluginNames[p.Name] = struct{}{}

		if len(p.Command) == 0 || strings.TrimSpace(p.Command[0]) == "" {
			return fmt.Errorf("plugins[%d].command must not be empty", i)
		}
		if p.Command[0] == "~" || strings.HasPrefix(p.Command[0], "~/") {
			expanded, err := expandHome(p.Command[0], homeDir)
			if err != nil {
				return fmt.Errorf("plugins[%d].command[0]: %w", i, err)
			}
			p.Command[0] = expanded
		}

		if p.Timeout != "" {
			d, err := time.ParseDuration(p.Timeout)
			if err != nil {
				return fmt.Errorf("plugins[%d].timeout %q: %w", i, p.Timeout, err)
			}
			if d <= 0 {
				return fmt.Errorf("plugins[%d].timeout must be > 0, got %q", i, p.Timeout)
			}
		} else {
			p.Timeout = "10s"
		}
	}

	for _, s := range cfg.ExemptSources {
		if strings.TrimSpace(s) == "" {
			return errors.New("exempt_sources must not contain empty source names")
		}
		if !IsBuiltinSource(s) {
			if _, ok := pluginNames[s]; !ok {
				return fmt.Errorf("unknown source %q in exempt_sources", s)
			}
		}
	}

	return nil
}

func validateConfigPath(p, field, homeDir string) error {
	if strings.TrimSpace(p) == "" {
		return fmt.Errorf("%s contains empty path", field)
	}
	if p == "~" || strings.HasPrefix(p, "~/") {
		if _, err := expandHome(p, homeDir); err != nil {
			return fmt.Errorf("%s path %q: %w", field, p, err)
		}
		return nil
	}
	if !filepath.IsAbs(p) {
		return fmt.Errorf("%s path %q must be absolute or start with ~/", field, p)
	}
	return nil
}

func expandHome(p, homeOverride string) (string, error) {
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
