package output

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"github.com/adystag/crumb/internal/model"
)

// WriteSourcesTable writes configured Sources as an aligned table.
func WriteSourcesTable(w io.Writer, sources []model.SourceInfo) error {
	if len(sources) == 0 {
		return nil
	}

	nameW := len("SOURCE")
	typeW := len("TYPE")
	statusW := len("STATUS")
	for _, s := range sources {
		nameW = max(nameW, len(s.Name))
		typeW = max(typeW, len(s.Type))
		status := "enabled"
		if !s.Enabled {
			status = "disabled"
		}
		statusW = max(statusW, len(status))
	}

	bw := bufio.NewWriter(w)
	if _, err := fmt.Fprintf(bw, "%-*s  %-*s  %-*s  EXEMPT\n", nameW, "SOURCE", typeW, "TYPE", statusW, "STATUS"); err != nil {
		return err
	}
	for _, s := range sources {
		status := "enabled"
		if !s.Enabled {
			status = "disabled"
		}
		exempt := "no"
		if s.Exempt {
			exempt = "yes"
		}
		if _, err := fmt.Fprintf(bw, "%-*s  %-*s  %-*s  %s\n", nameW, s.Name, typeW, s.Type, statusW, status, exempt); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// WriteSourcesJSON writes configured Sources as a JSON array ([] when empty).
func WriteSourcesJSON(w io.Writer, sources []model.SourceInfo) error {
	if sources == nil {
		sources = []model.SourceInfo{}
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	return enc.Encode(sources)
}
