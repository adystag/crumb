package output_test

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/output"
)

func TestWriteJSONEmptyIsArrayNotNull(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []model.AuditEntry
	}{
		{name: "nil slice", entries: nil},
		{name: "empty slice", entries: []model.AuditEntry{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := output.WriteJSON(&buf, tc.entries); err != nil {
				t.Fatalf("WriteJSON() error: %v", err)
			}
			got := strings.TrimSpace(buf.String())
			if got != "[]" {
				t.Fatalf("WriteJSON() = %q, want %q", got, "[]")
			}
			var decoded []any
			if err := json.Unmarshal(buf.Bytes(), &decoded); err != nil {
				t.Fatalf("json.Unmarshal(%q) error: %v", buf.String(), err)
			}
			if decoded == nil || len(decoded) != 0 {
				t.Errorf("decoded = %#v, want non-nil empty slice", decoded)
			}
		})
	}
}

func TestWriteJSONPopulatedEntriesAndOmitempty(t *testing.T) {
	bangkok := time.FixedZone("+07", 7*3600)
	mod1 := time.Date(2026, 12, 11, 10, 15, 0, 0, bangkok)
	mod2 := time.Date(2026, 12, 10, 8, 40, 0, 0, bangkok)

	entries := []model.AuditEntry{
		{
			Entry: model.Entry{
				Source:  "path",
				ID:      "/usr/local/bin/rg",
				Name:    "rg",
				Path:    "/usr/local/bin/rg",
				Mode:    0o755,
				Owner:   "adystag",
				Group:   "adystag",
				Size:    int64Ptr(4404019),
				ModTime: &mod1,
			},
			Exempt: false,
		},
		{
			Entry: model.Entry{
				Source:        "path",
				ID:            "/home/adystag/.local/bin/fd",
				Name:          "fd",
				Path:          "/home/adystag/.local/bin/fd",
				Mode:          fs.ModeSymlink | 0o777,
				Owner:         "adystag",
				Group:         "adystag",
				Size:          int64Ptr(0),
				ModTime:       &mod2,
				SymlinkTarget: "/opt/fd/bin/fd",
			},
			Exempt: true,
		},
		{
			Entry: model.Entry{
				Source: "flatpak",
				ID:     "user/org.mozilla.firefox/x86_64/stable",
				Name:   "org.mozilla.firefox",
				Metadata: map[string]string{
					"installation": "user",
					"branch":       "stable",
				},
			},
			Exempt: false,
		},
	}

	var buf bytes.Buffer
	if err := output.WriteJSON(&buf, entries); err != nil {
		t.Fatalf("WriteJSON() error: %v", err)
	}

	dec := json.NewDecoder(&buf)
	dec.UseNumber()
	var got []map[string]any
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("Decode() error: %v\nraw:\n%s", err, buf.String())
	}
	if len(got) != 3 {
		t.Fatalf("len(got) = %d, want 3", len(got))
	}

	// 1. Regular filesystem entry: required fields + fs optional fields, no symlink_target/metadata.
	e0 := got[0]
	assertJSONField(t, e0, "source", "path")
	assertJSONField(t, e0, "id", "/usr/local/bin/rg")
	assertJSONField(t, e0, "name", "rg")
	assertJSONField(t, e0, "exempt", false)
	assertJSONField(t, e0, "path", "/usr/local/bin/rg")
	assertJSONField(t, e0, "mode", "-rwxr-xr-x")
	assertJSONField(t, e0, "owner", "adystag")
	assertJSONField(t, e0, "group", "adystag")
	assertJSONField(t, e0, "size", json.Number("4404019"))
	assertJSONField(t, e0, "mod_time", "2026-12-11T10:15:00+07:00")
	assertJSONMissing(t, e0, "symlink_target", "metadata")

	// Verify mod_time parses cleanly as RFC 3339.
	if _, err := time.Parse(time.RFC3339, e0["mod_time"].(string)); err != nil {
		t.Errorf("mod_time %q is not valid RFC 3339: %v", e0["mod_time"], err)
	}

	// 2. Symlink entry: exempt=true, size=0 retained, symlink_target present.
	e1 := got[1]
	assertJSONField(t, e1, "exempt", true)
	assertJSONField(t, e1, "mode", "lrwxrwxrwx")
	assertJSONField(t, e1, "size", json.Number("0"))
	assertJSONField(t, e1, "symlink_target", "/opt/fd/bin/fd")
	assertJSONMissing(t, e1, "metadata")

	// 3. Non-filesystem entry: metadata present, absent optional fields omitted.
	e2 := got[2]
	assertJSONField(t, e2, "source", "flatpak")
	assertJSONField(t, e2, "id", "user/org.mozilla.firefox/x86_64/stable")
	assertJSONField(t, e2, "name", "org.mozilla.firefox")
	assertJSONField(t, e2, "exempt", false)
	meta, ok := e2["metadata"].(map[string]any)
	if !ok || meta["installation"] != "user" || meta["branch"] != "stable" {
		t.Errorf("e2[metadata] = %#v, want installation=user, branch=stable", e2["metadata"])
	}
	assertJSONMissing(t, e2, "path", "mode", "owner", "group", "size", "mod_time", "symlink_target")
}

func assertJSONField(t *testing.T, obj map[string]any, key string, want any) {
	t.Helper()
	got, ok := obj[key]
	if !ok {
		t.Errorf("missing key %q", key)
		return
	}
	if got != want {
		t.Errorf("key %q = %#v (%T), want %#v (%T)", key, got, got, want, want)
	}
}

func assertJSONMissing(t *testing.T, obj map[string]any, keys ...string) {
	t.Helper()
	for _, k := range keys {
		if v, exists := obj[k]; exists {
			t.Errorf("key %q unexpectedly present with value %#v", k, v)
		}
	}
}
