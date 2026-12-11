package baseline_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/baseline"
	"github.com/adystag/crumb/internal/model"
)

func TestResolvePathPrecedence(t *testing.T) {
	tests := []struct {
		name    string
		opts    baseline.PathOptions
		want    string
		wantErr bool
	}{
		{
			name: "flag beats env and xdg and home",
			opts: baseline.PathOptions{
				FlagPath:     "/custom/flag/baseline.json",
				FlagSet:      true,
				EnvBaseline:  "/custom/env/baseline.json",
				XDGStateHome: "/custom/xdg",
				HomeDir:      "/home/alice",
			},
			want: "/custom/flag/baseline.json",
		},
		{
			name: "empty explicit flag errors",
			opts: baseline.PathOptions{
				FlagPath: "   ",
				FlagSet:  true,
				HomeDir:  "/home/alice",
			},
			wantErr: true,
		},
		{
			name: "env beats xdg and home",
			opts: baseline.PathOptions{
				EnvBaseline:  "/custom/env/baseline.json",
				XDGStateHome: "/custom/xdg",
				HomeDir:      "/home/alice",
			},
			want: "/custom/env/baseline.json",
		},
		{
			name: "xdg state home beats home fallback",
			opts: baseline.PathOptions{
				XDGStateHome: "/custom/xdg",
				HomeDir:      "/home/alice",
			},
			want: filepath.Join("/custom/xdg", "crumb", "baseline.json"),
		},
		{
			name: "home fallback when xdg unset",
			opts: baseline.PathOptions{
				HomeDir: "/home/alice",
			},
			want: filepath.Join("/home/alice", ".local", "state", "crumb", "baseline.json"),
		},
		{
			name: "tilde expansion in flag and env",
			opts: baseline.PathOptions{
				EnvBaseline: "~/state/my-baseline.json",
				HomeDir:     "/home/alice",
			},
			want: "/home/alice/state/my-baseline.json",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := baseline.ResolvePath(tc.opts)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ResolvePath() error = nil, want error")
				}
				return
			}
			if err != nil {
				t.Fatalf("ResolvePath() unexpected error: %v", err)
			}
			if got != tc.want {
				t.Errorf("ResolvePath() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSaveAndLoadCanonicalEnvelope(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "nested", "state", "baseline.json")

	size := int64(42)
	modTime := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	entries := []model.Entry{
		{
			Source:        "path",
			ID:            "/usr/bin/zcat",
			Name:          "zcat",
			Path:          "/usr/bin/zcat",
			Mode:          0o755,
			Owner:         "root",
			Group:         "root",
			Size:          &size,
			ModTime:       &modTime,
			SymlinkTarget: "gzip",
		},
		{
			Source: "flatpak",
			ID:     "user/org.mozilla.firefox/x86_64/stable",
			Name:   "org.mozilla.firefox",
			Size:   &size,
		},
		{
			Source: "path",
			ID:     "/usr/bin/awk",
			Name:   "awk",
			Path:   "/usr/bin/awk",
		},
	}

	createdAt := time.Date(2026, 12, 11, 3, 0, 0, 0, time.FixedZone("UTC+7", 7*3600))
	b := baseline.New(createdAt, "0.1.0", []string{"path", "flatpak", "nvm"}, entries)

	if err := baseline.Save(t.Context(), path, b); err != nil {
		t.Fatalf("Save() error: %v", err)
	}

	// Ensure no leftover temp files exist in target dir.
	dirEntries, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	if len(dirEntries) != 1 || dirEntries[0].Name() != "baseline.json" {
		t.Fatalf("unexpected directory contents after Save: %v", dirEntries)
	}

	// Inspect raw JSON schema to verify no volatile ls -l fields leaked in.
	rawBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var raw map[string]any
	if err := json.Unmarshal(rawBytes, &raw); err != nil {
		t.Fatalf("unmarshal raw JSON: %v", err)
	}
	if raw["schema_version"] != float64(1) {
		t.Errorf("schema_version = %v, want 1", raw["schema_version"])
	}
	if raw["created_at"] != "2026-12-10T20:00:00Z" {
		t.Errorf("created_at = %v, want UTC RFC3339 2026-12-10T20:00:00Z", raw["created_at"])
	}
	if raw["crumb_version"] != "0.1.0" {
		t.Errorf("crumb_version = %v, want 0.1.0", raw["crumb_version"])
	}
	rawItems := raw["items"].([]any)
	firstItem := rawItems[0].(map[string]any)
	for _, forbidden := range []string{"mode", "owner", "group", "size", "mod_time", "symlink_target", "exempt", "metadata"} {
		if _, ok := firstItem[forbidden]; ok {
			t.Errorf("baseline item unexpectedly contains volatile field %q: %v", forbidden, firstItem)
		}
	}
	// flatpak item has empty path, so path should be omitted.
	if _, ok := firstItem["path"]; ok {
		t.Errorf("flatpak item with empty path should omit 'path' field: %v", firstItem)
	}

	loaded, err := baseline.Load(path)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if !slices.Equal(loaded.Sources, []string{"flatpak", "nvm", "path"}) {
		t.Errorf("Sources = %v, want sorted [flatpak nvm path]", loaded.Sources)
	}
	if len(loaded.Entries) != 3 {
		t.Fatalf("len(Entries) = %d, want 3", len(loaded.Entries))
	}
	if loaded.Entries[0].Source != "flatpak" ||
		loaded.Entries[1].ID != "/usr/bin/awk" ||
		loaded.Entries[2].ID != "/usr/bin/zcat" {
		t.Errorf("unexpected entry order: %+v", loaded.Entries)
	}

	if !loaded.Contains("path", "/usr/bin/awk") {
		t.Errorf("Contains(path, /usr/bin/awk) = false, want true")
	}
	if loaded.Contains("nvm", "/usr/bin/awk") {
		t.Errorf("Contains(nvm, /usr/bin/awk) = true, want false (source mismatch)")
	}
	if loaded.Contains("path", "/usr/bin/missing") {
		t.Errorf("Contains(path, /usr/bin/missing) = true, want false")
	}
}

func TestSaveAtomicPreservesExistingOnCancelOrError(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "baseline.json")
	original := []byte(`{"schema_version":1,"created_at":"2026-12-11T00:00:00Z","crumb_version":"0.1.0","sources":[],"items":[]}` + "\n")
	if err := os.WriteFile(path, original, 0o600); err != nil {
		t.Fatal(err)
	}

	canceledCtx, cancel := context.WithCancel(t.Context())
	cancel()

	b := baseline.New(time.Now(), "0.1.0", []string{"path"}, []model.Entry{
		{Source: "path", ID: "/usr/bin/new", Name: "new", Path: "/usr/bin/new"},
	})
	err := baseline.Save(canceledCtx, path, b)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Save(canceledCtx) error = %v, want context.Canceled", err)
	}

	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(original) {
		t.Errorf("existing baseline modified on canceled Save: got %q, want %q", after, original)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "baseline.json" {
		t.Errorf("leftover temp files after canceled Save: %v", entries)
	}
}

func TestLoadErrors(t *testing.T) {
	t.Run("missing file returns ErrNotFound and os.ErrNotExist", func(t *testing.T) {
		_, err := baseline.Load(filepath.Join(t.TempDir(), "missing.json"))
		if !errors.Is(err, baseline.ErrNotFound) || !errors.Is(err, os.ErrNotExist) {
			t.Errorf("Load(missing) = %v, want ErrNotFound and os.ErrNotExist", err)
		}
	})

	t.Run("corrupt json fails hard", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "baseline.json")
		if err := os.WriteFile(p, []byte("{not json"), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := baseline.Load(p)
		if err == nil || errors.Is(err, baseline.ErrNotFound) {
			t.Errorf("Load(corrupt) = %v, want non-NotFound error", err)
		}
	})

	t.Run("empty file fails hard", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "baseline.json")
		if err := os.WriteFile(p, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := baseline.Load(p)
		if err == nil || errors.Is(err, baseline.ErrNotFound) {
			t.Errorf("Load(empty) = %v, want non-NotFound error", err)
		}
	})

	t.Run("trailing data fails hard", func(t *testing.T) {
		p := filepath.Join(t.TempDir(), "baseline.json")
		if err := os.WriteFile(p, []byte(`{"schema_version":1,"created_at":"2026-12-11T00:00:00Z","crumb_version":"0.1.0","sources":[],"items":[]}{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := baseline.Load(p)
		if err == nil || errors.Is(err, baseline.ErrNotFound) {
			t.Errorf("Load(trailing) = %v, want non-NotFound error", err)
		}
	})

	t.Run("unsupported schema version fails with ErrUnsupportedSchema", func(t *testing.T) {
		for _, payload := range []string{
			`{"schema_version":2,"created_at":"2026-12-11T00:00:00Z","future_field":true}`,
			`{"schema_version":0,"created_at":"2026-12-11T00:00:00Z"}`,
		} {
			p := filepath.Join(t.TempDir(), "baseline.json")
			if err := os.WriteFile(p, []byte(payload), 0o600); err != nil {
				t.Fatal(err)
			}
			_, err := baseline.Load(p)
			if !errors.Is(err, baseline.ErrUnsupportedSchema) {
				t.Errorf("Load(%s) = %v, want ErrUnsupportedSchema", payload, err)
			}
		}
	})

	t.Run("unreadable file fails hard", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root bypasses 0000 permissions")
		}
		p := filepath.Join(t.TempDir(), "baseline.json")
		if err := os.WriteFile(p, []byte(`{}`), 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o600) })

		_, err := baseline.Load(p)
		if err == nil || errors.Is(err, baseline.ErrNotFound) {
			t.Errorf("Load(unreadable) = %v, want non-NotFound error", err)
		}
	})
}

func TestInspectStatus(t *testing.T) {
	created := time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC)
	b := baseline.New(created, "0.1.0", []string{"path", "nvm"}, []model.Entry{
		{Source: "path", ID: "/usr/bin/a", Name: "a", Path: "/usr/bin/a"},
		{Source: "path", ID: "/usr/bin/b", Name: "b", Path: "/usr/bin/b"},
	})

	st := baseline.Inspect(b, "/tmp/state/baseline.json")
	if !st.Exists {
		t.Fatalf("Exists = false, want true")
	}
	if st.Path != "/tmp/state/baseline.json" {
		t.Errorf("Path = %q, want /tmp/state/baseline.json", st.Path)
	}
	if !st.CreatedAt.Equal(created) {
		t.Errorf("CreatedAt = %v, want %v", st.CreatedAt, created)
	}
	if st.CrumbVersion != "0.1.0" {
		t.Errorf("CrumbVersion = %q, want 0.1.0", st.CrumbVersion)
	}
	if st.TotalEntries != 2 {
		t.Errorf("TotalEntries = %d, want 2", st.TotalEntries)
	}
	wantCounts := []baseline.SourceCount{
		{Source: "nvm", Count: 0},
		{Source: "path", Count: 2},
	}
	if !slices.Equal(st.Sources, wantCounts) {
		t.Errorf("Sources = %+v, want %+v", st.Sources, wantCounts)
	}
}
