// Package model defines Crumb's canonical Entry and AuditEntry types.
package model

import (
	"cmp"
	"io/fs"
	"slices"
	"time"
)

// Entry represents a single installed executable or application discovered by a Source.
type Entry struct {
	Source        string            `json:"source"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Path          string            `json:"path,omitempty"`
	Mode          fs.FileMode       `json:"-"`
	Owner         string            `json:"owner,omitempty"`
	Group         string            `json:"group,omitempty"`
	Size          *int64            `json:"size,omitempty"`
	ModTime       *time.Time        `json:"mod_time,omitempty"`
	SymlinkTarget string            `json:"symlink_target,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// AuditEntry wraps a discovered Entry with audit evaluation state.
type AuditEntry struct {
	Entry
	Exempt bool `json:"exempt"`
}

// SourceInfo describes a configured built-in or plugin Source.
type SourceInfo struct {
	Name    string   `json:"name"`
	Type    string   `json:"type"`
	Enabled bool     `json:"enabled"`
	Exempt  bool     `json:"exempt"`
	Timeout string   `json:"timeout,omitempty"`
	Command []string `json:"command,omitempty"`
}

// SortEntries sorts entries canonically by (Source, ID).
func SortEntries(entries []Entry) {
	slices.SortFunc(entries, func(a, b Entry) int {
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}

// SortAuditEntries sorts audit entries canonically by (Source, ID).
func SortAuditEntries(entries []AuditEntry) {
	slices.SortFunc(entries, func(a, b AuditEntry) int {
		if c := cmp.Compare(a.Source, b.Source); c != 0 {
			return c
		}
		return cmp.Compare(a.ID, b.ID)
	})
}
