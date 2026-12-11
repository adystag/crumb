// Package output formats Crumb audit results for stdout.
package output

import (
	"bufio"
	"fmt"
	"io"
	"io/fs"
	"strconv"
	"time"

	"github.com/adystag/crumb/internal/model"
)

// TableOptions configures ls -l table rendering.
type TableOptions struct {
	Now time.Time
}

type tableRow struct {
	mode   string
	owner  string
	group  string
	size   string
	mtime  string
	source string
	target string
}

// WriteTable writes entries to w as an aligned flat ls -l-style table.
func WriteTable(w io.Writer, entries []model.AuditEntry, opts TableOptions) error {
	if len(entries) == 0 {
		return nil
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now()
	}

	rows := make([]tableRow, len(entries))
	var ownerW, groupW, sizeW, mtimeW, srcW int

	for i, e := range entries {
		owner := e.Owner
		if owner == "" {
			owner = "-"
		}
		group := e.Group
		if group == "" {
			group = "-"
		}
		row := tableRow{
			mode:   FormatMode(e.Mode),
			owner:  owner,
			group:  group,
			size:   FormatSize(e.Size),
			mtime:  FormatTime(e.ModTime, now),
			source: "[" + e.Source + "]",
			target: formatTarget(e),
		}
		rows[i] = row

		ownerW = max(ownerW, len(row.owner))
		groupW = max(groupW, len(row.group))
		sizeW = max(sizeW, len(row.size))
		mtimeW = max(mtimeW, len(row.mtime))
		srcW = max(srcW, len(row.source))
	}

	bw := bufio.NewWriter(w)
	for _, r := range rows {
		if _, err := fmt.Fprintf(
			bw,
			"%-10s  %-*s %-*s %*s %-*s  %-*s  %s\n",
			r.mode,
			ownerW, r.owner,
			groupW, r.group,
			sizeW, r.size,
			mtimeW, r.mtime,
			srcW, r.source,
			r.target,
		); err != nil {
			return err
		}
	}
	return bw.Flush()
}

// FormatMode renders a POSIX 10-character ls -l mode string.
func FormatMode(mode fs.FileMode) string {
	if mode == 0 {
		return "----------"
	}

	var buf [10]byte
	switch {
	case mode&fs.ModeSymlink != 0:
		buf[0] = 'l'
	case mode&fs.ModeDir != 0:
		buf[0] = 'd'
	case mode&fs.ModeNamedPipe != 0:
		buf[0] = 'p'
	case mode&fs.ModeSocket != 0:
		buf[0] = 's'
	case mode&fs.ModeCharDevice != 0:
		buf[0] = 'c'
	case mode&fs.ModeDevice != 0:
		buf[0] = 'b'
	default:
		buf[0] = '-'
	}

	const rwx = "rwxrwxrwx"
	perm := mode.Perm()
	for i := range 9 {
		if perm&(1<<uint(8-i)) != 0 {
			buf[1+i] = rwx[i]
		} else {
			buf[1+i] = '-'
		}
	}

	if mode&fs.ModeSetuid != 0 {
		if buf[3] == 'x' {
			buf[3] = 's'
		} else {
			buf[3] = 'S'
		}
	}
	if mode&fs.ModeSetgid != 0 {
		if buf[6] == 'x' {
			buf[6] = 's'
		} else {
			buf[6] = 'S'
		}
	}
	if mode&fs.ModeSticky != 0 {
		if buf[9] == 'x' {
			buf[9] = 't'
		} else {
			buf[9] = 'T'
		}
	}

	return string(buf[:])
}

// FormatSize formats a byte count in ls -lh style (bytes up to 1023, then K/M/G/T).
func FormatSize(size *int64) string {
	if size == nil || *size < 0 {
		return "-"
	}
	n := *size
	if n < 1024 {
		return strconv.FormatInt(n, 10)
	}

	units := [...]string{"K", "M", "G", "T", "P", "E"}
	val := float64(n)
	idx := -1
	for val >= 1024 && idx < len(units)-1 {
		val /= 1024
		idx++
	}
	if val < 10 {
		s := fmt.Sprintf("%.1f", val)
		if s == "10.0" {
			return "10" + units[idx]
		}
		return s + units[idx]
	}
	return fmt.Sprintf("%.0f%s", val, units[idx])
}

// FormatTime formats a modification timestamp in ls -l style.
func FormatTime(t *time.Time, now time.Time) string {
	if t == nil {
		return "-"
	}
	sixMonthsAgo := now.AddDate(0, -6, 0)
	if t.Before(sixMonthsAgo) || t.After(now.Add(time.Minute)) {
		return t.Format("Jan _2  2006")
	}
	return t.Format("Jan _2 15:04")
}

func formatTarget(e model.AuditEntry) string {
	target := e.Path
	if target == "" {
		if e.Source == "flatpak" {
			inst := e.Metadata["installation"]
			branch := e.Metadata["branch"]
			if inst != "" && branch != "" {
				target = fmt.Sprintf("%s (%s, %s)", e.Name, inst, branch)
			} else {
				target = e.Name
			}
		} else {
			target = e.Name
		}
	}
	if e.SymlinkTarget != "" {
		target += " -> " + e.SymlinkTarget
	}
	if e.Exempt {
		target += "  [exempt]"
	}
	return target
}
