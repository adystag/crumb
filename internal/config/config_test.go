package config_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/adystag/crumb/internal/config"
)

func TestStripJSONC(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    string
		wantErr bool
	}{
		{
			name: "line and block comments plus trailing commas",
			input: `{
				// line comment
				"a": 1, /* block comment */
				/* multi-line
				   comment */
				"b": [
					"x",
					"y", // trailing comma in array
				], // trailing comma in object
			}`,
			want: `{"a":1,"b":["x","y"]}`,
		},
		{
			name: "preserves comment markers and commas inside strings",
			input: `{
				"url": "https://example.com/a/*b*/",
				"escaped": "quote \" // not comment /* still string */ ,]",
				"backslash": "ends with \\", // real comment
			}`,
			want: `{"url":"https://example.com/a/*b*/","escaped":"quote \" // not comment /* still string */ ,]","backslash":"ends with \\"}`,
		},
		{
			name: "trailing comma separated by comment from closing brace",
			input: `{
				"x": true, /* comment before brace */
			}`,
			want: `{"x":true}`,
		},
		{
			name:    "unterminated block comment errors",
			input:   `{"a": 1 /* unterminated }`,
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := config.StripJSONC([]byte(tc.input))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("StripJSONC() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("StripJSONC() error: %v", err)
			}

			// Verify output is valid JSON matching tc.want semantically.
			var gotVal, wantVal any
			if err := json.Unmarshal(got, &gotVal); err != nil {
				t.Fatalf("output is not valid JSON: %v\nraw:\n%s", err, string(got))
			}
			if err := json.Unmarshal([]byte(tc.want), &wantVal); err != nil {
				t.Fatalf("test bug: want is not valid JSON: %v", err)
			}
			gotCanon, _ := json.Marshal(gotVal)
			wantCanon, _ := json.Marshal(wantVal)
			if string(gotCanon) != string(wantCanon) {
				t.Errorf("StripJSONC() = %s, want %s", gotCanon, wantCanon)
			}
		})
	}
}

func TestResolvePathPrecedence(t *testing.T) {
	tests := []struct {
		name         string
		opts         config.PathOptions
		wantPath     string
		wantExplicit bool
		wantErr      bool
	}{
		{
			name: "flag beats env and xdg and home",
			opts: config.PathOptions{
				FlagPath:      "/custom/flag/config.jsonc",
				FlagSet:       true,
				EnvConfig:     "/custom/env/config.jsonc",
				XDGConfigHome: "/custom/xdg",
				HomeDir:       "/home/alice",
			},
			wantPath:     "/custom/flag/config.jsonc",
			wantExplicit: true,
		},
		{
			name: "empty explicit flag errors",
			opts: config.PathOptions{
				FlagPath: "  ",
				FlagSet:  true,
				HomeDir:  "/home/alice",
			},
			wantErr: true,
		},
		{
			name: "env beats xdg and home",
			opts: config.PathOptions{
				EnvConfig:     "/custom/env/config.jsonc",
				XDGConfigHome: "/custom/xdg",
				HomeDir:       "/home/alice",
			},
			wantPath:     "/custom/env/config.jsonc",
			wantExplicit: true,
		},
		{
			name: "xdg config home beats home fallback",
			opts: config.PathOptions{
				XDGConfigHome: "/custom/xdg",
				HomeDir:       "/home/alice",
			},
			wantPath:     filepath.Join("/custom/xdg", "crumb", "config.jsonc"),
			wantExplicit: false,
		},
		{
			name: "home fallback when xdg unset",
			opts: config.PathOptions{
				HomeDir: "/home/alice",
			},
			wantPath:     filepath.Join("/home/alice", ".config", "crumb", "config.jsonc"),
			wantExplicit: false,
		},
		{
			name: "tilde expansion in env",
			opts: config.PathOptions{
				EnvConfig: "~/dotfiles/crumb.jsonc",
				HomeDir:   "/home/alice",
			},
			wantPath:     "/home/alice/dotfiles/crumb.jsonc",
			wantExplicit: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, explicit, err := config.ResolvePath(tc.opts)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolvePath() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolvePath() unexpected error: %v", err)
			}
			if got != tc.wantPath || explicit != tc.wantExplicit {
				t.Errorf("ResolvePath() = (%q, %v), want (%q, %v)", got, explicit, tc.wantPath, tc.wantExplicit)
			}
		})
	}
}

func TestLoadConfig(t *testing.T) {
	t.Run("missing default config silently uses defaults", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "config.jsonc")
		cfg, err := config.Load(missing, config.LoadOptions{Explicit: false, HomeDir: "/home/alice"})
		if err != nil {
			t.Fatalf("Load(missing default) error: %v", err)
		}
		if cfg.Concurrency != nil {
			t.Errorf("Concurrency = %v, want nil", cfg.Concurrency)
		}
		for _, name := range []string{"path", "nvm", "flatpak"} {
			if !cfg.SourceEnabled(name) {
				t.Errorf("SourceEnabled(%q) = false, want true by default", name)
			}
		}
	})

	t.Run("missing explicit config fails with ErrNotFound", func(t *testing.T) {
		missing := filepath.Join(t.TempDir(), "explicit.jsonc")
		_, err := config.Load(missing, config.LoadOptions{Explicit: true, HomeDir: "/home/alice"})
		if !errors.Is(err, config.ErrNotFound) {
			t.Fatalf("Load(missing explicit) err = %v, want errors.Is(_, ErrNotFound)", err)
		}
	})

	t.Run("full valid JSONC config loads and preserves fields", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.jsonc")
		raw := `{
			// worker count
			"concurrency": 8,
			"exempt_paths": ["~/.local/bin",],
			"ignored_paths": ["/usr/sbin"],
			"exempt_sources": ["flatpak"],
			"sources": {
				"path": { "enabled": true },
				"nvm": { "enabled": false },
				"flatpak": { "enabled": true },
			},
			"plugins": [
				{
					"name": "cargo",
					"command": ["~/.config/crumb/plugins/cargo.sh", "--all"],
					"timeout": "15s",
					"enabled": true,
				},
			],
		}`
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg, err := config.Load(p, config.LoadOptions{Explicit: true, HomeDir: "/home/alice"})
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if cfg.Concurrency == nil || *cfg.Concurrency != 8 {
			t.Errorf("Concurrency = %v, want 8", cfg.Concurrency)
		}
		if !slices.Equal(cfg.ExemptPaths, []string{"~/.local/bin"}) {
			t.Errorf("ExemptPaths = %v, want [~/.local/bin]", cfg.ExemptPaths)
		}
		if !slices.Equal(cfg.IgnoredPaths, []string{"/usr/sbin"}) {
			t.Errorf("IgnoredPaths = %v, want [/usr/sbin]", cfg.IgnoredPaths)
		}
		if !slices.Equal(cfg.ExemptSources, []string{"flatpak"}) {
			t.Errorf("ExemptSources = %v, want [flatpak]", cfg.ExemptSources)
		}
		if !cfg.SourceEnabled("path") || cfg.SourceEnabled("nvm") || !cfg.SourceEnabled("flatpak") {
			t.Errorf("unexpected source enabled states: path=%v nvm=%v flatpak=%v",
				cfg.SourceEnabled("path"), cfg.SourceEnabled("nvm"), cfg.SourceEnabled("flatpak"))
		}
		if len(cfg.Plugins) != 1 || cfg.Plugins[0].Name != "cargo" {
			t.Fatalf("Plugins = %+v, want 1 plugin cargo", cfg.Plugins)
		}
		if cfg.Plugins[0].Command[0] != "/home/alice/.config/crumb/plugins/cargo.sh" {
			t.Errorf("Plugin command[0] = %q, want expanded ~/...", cfg.Plugins[0].Command[0])
		}
	})

	t.Run("plugin defaults timeout to 10s, enabled to true, and supports exempt_sources", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "config.jsonc")
		raw := `{
			"exempt_sources": ["cargo"],
			"plugins": [
				{
					"name": "cargo",
					"command": ["/usr/bin/env", "cargo-plugin"]
				},
				{
					"name": "pipx",
					"command": ["~/bin/pipx-plugin"],
					"enabled": false
				}
			]
		}`
		if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
			t.Fatal(err)
		}

		cfg, err := config.Load(p, config.LoadOptions{Explicit: true, HomeDir: "/home/alice"})
		if err != nil {
			t.Fatalf("Load() error: %v", err)
		}
		if len(cfg.Plugins) != 2 {
			t.Fatalf("len(Plugins) = %d, want 2", len(cfg.Plugins))
		}
		if cfg.Plugins[0].Timeout != "10s" {
			t.Errorf("Plugins[0].Timeout = %q, want %q", cfg.Plugins[0].Timeout, "10s")
		}
		if !cfg.SourceEnabled("cargo") {
			t.Errorf("SourceEnabled(cargo) = false, want true by default")
		}
		if cfg.SourceEnabled("pipx") {
			t.Errorf("SourceEnabled(pipx) = true, want false")
		}
		if cfg.Plugins[1].Command[0] != "/home/alice/bin/pipx-plugin" {
			t.Errorf("Plugins[1].Command[0] = %q, want /home/alice/bin/pipx-plugin", cfg.Plugins[1].Command[0])
		}
	})

	t.Run("rejects unknown fields, invalid values, and relative paths", func(t *testing.T) {
		badConfigs := []struct {
			name string
			body string
		}{
			{name: "unknown top-level field", body: `{"concurrenc": 4}`},
			{name: "unknown source field", body: `{"sources": {"path": {"enable": true}}}`},
			{name: "unknown built-in source name", body: `{"sources": {"brew": {"enabled": true}}}`},
			{name: "concurrency zero", body: `{"concurrency": 0}`},
			{name: "concurrency negative", body: `{"concurrency": -2}`},
			{name: "relative exempt path", body: `{"exempt_paths": ["./bin"]}`},
			{name: "relative ignored path", body: `{"ignored_paths": ["usr/bin"]}`},
			{name: "empty path rule", body: `{"exempt_paths": [""]}`},
			{name: "unknown exempt source", body: `{"exempt_sources": ["bogus"]}`},
			{name: "plugin empty name", body: `{"plugins": [{"name": "", "command": ["/bin/true"]}]}`},
			{name: "plugin whitespace name", body: `{"plugins": [{"name": "   ", "command": ["/bin/true"]}]}`},
			{name: "plugin reuses builtin path", body: `{"plugins": [{"name": "path", "command": ["/bin/true"]}]}`},
			{name: "plugin reuses builtin nvm", body: `{"plugins": [{"name": "nvm", "command": ["/bin/true"]}]}`},
			{name: "plugin reuses builtin flatpak", body: `{"plugins": [{"name": "flatpak", "command": ["/bin/true"]}]}`},
			{name: "plugin duplicate name", body: `{"plugins": [{"name": "p1", "command": ["/bin/true"]}, {"name": "p1", "command": ["/bin/true"]}]}`},
			{name: "plugin empty command", body: `{"plugins": [{"name": "p1", "command": []}]}`},
			{name: "plugin empty command[0]", body: `{"plugins": [{"name": "p1", "command": ["   "]}]}`},
			{name: "plugin zero timeout", body: `{"plugins": [{"name": "p1", "command": ["/bin/true"], "timeout": "0s"}]}`},
			{name: "plugin negative timeout", body: `{"plugins": [{"name": "p1", "command": ["/bin/true"], "timeout": "-5s"}]}`},
			{name: "plugin unparseable timeout", body: `{"plugins": [{"name": "p1", "command": ["/bin/true"], "timeout": "abc"}]}`},
			{name: "top-level null", body: `null`},
			{name: "trailing JSON object", body: `{} {}`},
		}

		for _, tc := range badConfigs {
			t.Run(tc.name, func(t *testing.T) {
				p := filepath.Join(t.TempDir(), "config.jsonc")
				if err := os.WriteFile(p, []byte(tc.body), 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := config.Load(p, config.LoadOptions{Explicit: true, HomeDir: "/home/alice"}); err == nil {
					t.Fatalf("Load(%s) = nil error, want validation/parse error", tc.name)
				}
			})
		}
	})
}
