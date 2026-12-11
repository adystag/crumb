package output

import (
	"encoding/json"
	"io"

	"github.com/adystag/crumb/internal/baseline"
)

// WriteStatusJSON writes Baseline inspection metadata as formatted JSON.
func WriteStatusJSON(w io.Writer, st baseline.Status) error {
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(st)
}
