package output

import (
	"bufio"
	"fmt"
	"io"

	"github.com/adystag/crumb/internal/model"
)

// WritePlain writes entries to w one per line using Path when present, otherwise ID.
func WritePlain(w io.Writer, entries []model.AuditEntry) error {
	if len(entries) == 0 {
		return nil
	}

	bw := bufio.NewWriter(w)
	for _, e := range entries {
		line := e.Path
		if line == "" {
			line = e.ID
		}
		if _, err := fmt.Fprintln(bw, line); err != nil {
			return err
		}
	}
	return bw.Flush()
}
