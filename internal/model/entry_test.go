package model_test

import (
	"testing"

	"github.com/adystag/crumb/internal/model"
)

func TestSortAuditEntriesOrdersBySourceThenID(t *testing.T) {
	entries := []model.AuditEntry{
		{Entry: model.Entry{Source: "path", ID: "/usr/local/bin/rg", Name: "rg"}},
		{Entry: model.Entry{Source: "nvm", ID: "/home/u/.nvm/versions/node/v22.0.0/bin/node", Name: "node"}},
		{Entry: model.Entry{Source: "path", ID: "/usr/bin/rg", Name: "rg"}},
		{Entry: model.Entry{Source: "flatpak", ID: "user/org.mozilla.firefox/x86_64/stable", Name: "org.mozilla.firefox"}},
	}

	model.SortAuditEntries(entries)

	want := []struct {
		source string
		id     string
	}{
		{"flatpak", "user/org.mozilla.firefox/x86_64/stable"},
		{"nvm", "/home/u/.nvm/versions/node/v22.0.0/bin/node"},
		{"path", "/usr/bin/rg"},
		{"path", "/usr/local/bin/rg"},
	}

	if len(entries) != len(want) {
		t.Fatalf("len(entries) = %d, want %d", len(entries), len(want))
	}
	for i, w := range want {
		if entries[i].Source != w.source || entries[i].ID != w.id {
			t.Errorf("entries[%d] = (%q, %q), want (%q, %q)", i, entries[i].Source, entries[i].ID, w.source, w.id)
		}
	}
}
