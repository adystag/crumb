package output_test

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
	"time"

	"github.com/adystag/crumb/internal/model"
	"github.com/adystag/crumb/internal/output"
)

func int64Ptr(v int64) *int64 { return &v }

func TestFormatTableAlignmentModesSizesAndTimestamps(t *testing.T) {
	loc := time.FixedZone("UTC", 0)
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, loc)
	recent := time.Date(2026, 12, 11, 10, 15, 0, 0, loc)
	recentSingleDay := time.Date(2026, 12, 9, 14, 22, 0, 0, loc)
	old := time.Date(2025, 1, 5, 8, 0, 0, 0, loc)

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
				Size:    int64Ptr(4404019), // 4.2M
				ModTime: &recent,
			},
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
				Size:          int64Ptr(38),
				ModTime:       &recentSingleDay,
				SymlinkTarget: "/opt/fd/bin/fd",
			},
			Exempt: true,
		},
		{
			Entry: model.Entry{
				Source:  "path",
				ID:      "/usr/bin/sudo",
				Name:    "sudo",
				Path:    "/usr/bin/sudo",
				Mode:    fs.ModeSetuid | 0o755,
				Owner:   "root",
				Group:   "root",
				Size:    int64Ptr(1024),
				ModTime: &old,
			},
		},
		{
			Entry: model.Entry{
				Source: "flatpak",
				ID:     "user/org.mozilla.firefox/x86_64/stable",
				Name:   "org.mozilla.firefox",
				Size:   int64Ptr(248 * 1024 * 1024),
				Metadata: map[string]string{
					"installation": "user",
					"branch":       "stable",
				},
			},
		},
	}

	var buf bytes.Buffer
	if err := output.WriteTable(&buf, entries, output.TableOptions{Now: now}); err != nil {
		t.Fatalf("WriteTable() error: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d lines, want 4:\n%s", len(lines), buf.String())
	}

	wantLines := []string{
		"-rwxr-xr-x  adystag adystag 4.2M Dec 11 10:15  [path]     /usr/local/bin/rg",
		"lrwxrwxrwx  adystag adystag   38 Dec  9 14:22  [path]     /home/adystag/.local/bin/fd -> /opt/fd/bin/fd  [exempt]",
		"-rwsr-xr-x  root    root    1.0K Jan  5  2025  [path]     /usr/bin/sudo",
		"----------  -       -       248M -             [flatpak]  org.mozilla.firefox (user, stable)",
	}
	for i, want := range wantLines {
		if lines[i] != want {
			t.Errorf("line %d:\n got: %q\nwant: %q", i, lines[i], want)
		}
	}
}

func TestWriteTableEmptyProducesNoOutput(t *testing.T) {
	var buf bytes.Buffer
	if err := output.WriteTable(&buf, nil, output.TableOptions{}); err != nil {
		t.Fatalf("WriteTable(nil) error: %v", err)
	}
	if buf.Len() != 0 {
		t.Errorf("WriteTable(nil) wrote %q, want empty", buf.String())
	}
}

func TestWriteTableNonFilesystemAndExemptFlatpakEntries(t *testing.T) {
	entries := []model.AuditEntry{
		{
			Entry: model.Entry{
				Source: "flatpak",
				ID:     "system (extra)/org.gnome.Calculator/x86_64/stable",
				Name:   "org.gnome.Calculator",
				Metadata: map[string]string{
					"installation": "system (extra)",
					"branch":       "stable",
				},
			},
			Exempt: true,
		},
		{
			Entry: model.Entry{
				Source: "flatpak",
				ID:     "user/org.mozilla.firefox/x86_64/stable",
				Name:   "org.mozilla.firefox",
				Size:   int64Ptr(248 * 1024 * 1024),
				Metadata: map[string]string{
					"installation": "user",
					"branch":       "stable",
				},
			},
		},
		{
			Entry: model.Entry{
				Source: "custom",
				ID:     "custom-tool",
				Name:   "custom-tool",
			},
			Exempt: true,
		},
	}

	var buf bytes.Buffer
	if err := output.WriteTable(&buf, entries, output.TableOptions{}); err != nil {
		t.Fatalf("WriteTable() error: %v", err)
	}

	lines := strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n")
	wantLines := []string{
		"----------  - -    - -  [flatpak]  org.gnome.Calculator (system (extra), stable)  [exempt]",
		"----------  - - 248M -  [flatpak]  org.mozilla.firefox (user, stable)",
		"----------  - -    - -  [custom]   custom-tool  [exempt]",
	}
	if len(lines) != len(wantLines) {
		t.Fatalf("got %d lines, want %d:\n%s", len(lines), len(wantLines), buf.String())
	}
	for i, want := range wantLines {
		if lines[i] != want {
			t.Errorf("line %d:\n got: %q\nwant: %q", i, lines[i], want)
		}
	}
}

func TestFormatSizeBoundaries(t *testing.T) {
	tests := []struct {
		name string
		size *int64
		want string
	}{
		{name: "nil", size: nil, want: "-"},
		{name: "zero", size: int64Ptr(0), want: "0"},
		{name: "max bytes", size: int64Ptr(1023), want: "1023"},
		{name: "1 KiB", size: int64Ptr(1024), want: "1.0K"},
		{name: "9.9 KiB", size: int64Ptr(9900), want: "9.7K"},
		{name: "10 KiB", size: int64Ptr(10 * 1024), want: "10K"},
		{name: "1 GiB", size: int64Ptr(1024 * 1024 * 1024), want: "1.0G"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := output.FormatSize(tc.size); got != tc.want {
				t.Errorf("FormatSize(%v) = %q, want %q", tc.size, got, tc.want)
			}
		})
	}
}
