package output_test

import (
	"bytes"
	"io/fs"
	"testing"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/output"
)

func TestWritePlainEmptyProducesNoOutput(t *testing.T) {
	for _, tc := range []struct {
		name    string
		entries []model.AuditEntry
	}{
		{name: "nil slice", entries: nil},
		{name: "empty slice", entries: []model.AuditEntry{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			if err := output.WritePlain(&buf, tc.entries); err != nil {
				t.Fatalf("WritePlain() error: %v", err)
			}
			if buf.Len() != 0 {
				t.Errorf("WritePlain() wrote %q, want empty", buf.String())
			}
		})
	}
}

func TestWritePlainEmitsPathOrIDOnly(t *testing.T) {
	entries := []model.AuditEntry{
		{
			Entry: model.Entry{
				Source: "flatpak",
				ID:     "user/org.mozilla.firefox/x86_64/stable",
				Name:   "org.mozilla.firefox",
			},
			Exempt: true,
		},
		{
			Entry: model.Entry{
				Source:        "path",
				ID:            "/home/adystag/.local/bin/fd",
				Name:          "fd",
				Path:          "/home/adystag/.local/bin/fd",
				Mode:          fs.ModeSymlink | 0o777,
				SymlinkTarget: "/opt/fd/bin/fd",
			},
			Exempt: true,
		},
		{
			Entry: model.Entry{
				Source: "path",
				ID:     "/usr/local/bin/rg",
				Name:   "rg",
				Path:   "/usr/local/bin/rg",
				Mode:   0o755,
			},
		},
	}

	var buf bytes.Buffer
	if err := output.WritePlain(&buf, entries); err != nil {
		t.Fatalf("WritePlain() error: %v", err)
	}

	want := "user/org.mozilla.firefox/x86_64/stable\n/home/adystag/.local/bin/fd\n/usr/local/bin/rg\n"
	if buf.String() != want {
		t.Errorf("WritePlain() =\n%q\nwant:\n%q", buf.String(), want)
	}
}
