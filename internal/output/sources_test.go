package output_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/output"
)

func TestWriteSourcesTableAndJSON(t *testing.T) {
	sources := []model.SourceInfo{
		{
			Name:    "cargo",
			Type:    "plugin",
			Enabled: true,
			Exempt:  false,
			Timeout: "10s",
			Command: []string{"/home/alice/.config/crumb/plugins/cargo.sh"},
		},
		{
			Name:    "flatpak",
			Type:    "builtin",
			Enabled: true,
			Exempt:  true,
		},
		{
			Name:    "nvm",
			Type:    "builtin",
			Enabled: false,
			Exempt:  false,
		},
		{
			Name:    "path",
			Type:    "builtin",
			Enabled: true,
			Exempt:  false,
		},
	}

	t.Run("table format aligns columns and renders type, enabled/disabled, and exempt status", func(t *testing.T) {
		var buf bytes.Buffer
		if err := output.WriteSourcesTable(&buf, sources); err != nil {
			t.Fatalf("WriteSourcesTable() error: %v", err)
		}
		lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
		want := []string{
			"SOURCE   TYPE     STATUS    EXEMPT",
			"cargo    plugin   enabled   no",
			"flatpak  builtin  enabled   yes",
			"nvm      builtin  disabled  no",
			"path     builtin  enabled   no",
		}
		if len(lines) != len(want) {
			t.Fatalf("got %d lines:\n%s\nwant %d lines", len(lines), buf.String(), len(want))
		}
		for i := range want {
			if lines[i] != want[i] {
				t.Errorf("line %d:\n got: %q\nwant: %q", i, lines[i], want[i])
			}
		}
	})

	t.Run("json format encodes array and omits empty plugin fields on builtins", func(t *testing.T) {
		var buf bytes.Buffer
		if err := output.WriteSourcesJSON(&buf, sources); err != nil {
			t.Fatalf("WriteSourcesJSON() error: %v", err)
		}
		var got []map[string]any
		if err := json.Unmarshal(buf.Bytes(), &got); err != nil {
			t.Fatalf("Unmarshal() error: %v\n%s", err, buf.String())
		}
		if len(got) != 4 {
			t.Fatalf("len(got) = %d, want 4", len(got))
		}
		assertJSONField(t, got[0], "name", "cargo")
		assertJSONField(t, got[0], "type", "plugin")
		assertJSONField(t, got[0], "enabled", true)
		assertJSONField(t, got[0], "exempt", false)
		assertJSONField(t, got[0], "timeout", "10s")
		assertJSONField(t, got[1], "name", "flatpak")
		assertJSONField(t, got[1], "type", "builtin")
		assertJSONField(t, got[1], "enabled", true)
		assertJSONField(t, got[1], "exempt", true)
		assertJSONMissing(t, got[1], "timeout", "command")
		assertJSONField(t, got[2], "name", "nvm")
		assertJSONField(t, got[2], "enabled", false)
	})

	t.Run("json format emits [] for nil slice", func(t *testing.T) {
		var buf bytes.Buffer
		if err := output.WriteSourcesJSON(&buf, nil); err != nil {
			t.Fatalf("WriteSourcesJSON(nil) error: %v", err)
		}
		if strings.TrimSpace(buf.String()) != "[]" {
			t.Errorf("WriteSourcesJSON(nil) = %q, want []", buf.String())
		}
	})
}
