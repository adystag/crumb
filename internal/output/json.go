package output

import (
	"encoding/json"
	"io"
	"time"

	"github.com/adystag/crumb/internal/model"
)

type jsonEntry struct {
	Source        string            `json:"source"`
	ID            string            `json:"id"`
	Name          string            `json:"name"`
	Exempt        bool              `json:"exempt"`
	Path          string            `json:"path,omitempty"`
	Mode          string            `json:"mode,omitempty"`
	Owner         string            `json:"owner,omitempty"`
	Group         string            `json:"group,omitempty"`
	Size          *int64            `json:"size,omitempty"`
	ModTime       *time.Time        `json:"mod_time,omitempty"`
	SymlinkTarget string            `json:"symlink_target,omitempty"`
	Metadata      map[string]string `json:"metadata,omitempty"`
}

// WriteJSON writes entries to w as a JSON array.
func WriteJSON(w io.Writer, entries []model.AuditEntry) error {
	out := make([]jsonEntry, 0, len(entries))
	for _, e := range entries {
		var mode string
		if e.Mode != 0 {
			mode = FormatMode(e.Mode)
		}
		out = append(out, jsonEntry{
			Source:        e.Source,
			ID:            e.ID,
			Name:          e.Name,
			Exempt:        e.Exempt,
			Path:          e.Path,
			Mode:          mode,
			Owner:         e.Owner,
			Group:         e.Group,
			Size:          e.Size,
			ModTime:       e.ModTime,
			SymlinkTarget: e.SymlinkTarget,
			Metadata:      e.Metadata,
		})
	}

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}
