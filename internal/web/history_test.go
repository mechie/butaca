package web

import (
	"slices"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// TestHistoryInWords checks that the change history can tell every
// change it shows: each column of each table in an entry's history (read
// from the schema, so a new migration's columns count) reads some way or
// is marked hidden, and every operation on those tables, and every field
// shown, has its words in the catalogs (whose parity another test checks).
func TestHistoryInWords(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	p := i18n.For(i18n.Default)
	need := func(id string) {
		t.Helper()
		if !p.Has(id) {
			t.Errorf("no message %q", id)
		}
	}
	for _, table := range store.HistoryTables {
		fields, ok := historyFields[table]
		if !ok {
			t.Errorf("%s: shown in the history, but not in historyFields", table)
			continue
		}
		rows, err := d.QueryContext(t.Context(), `SELECT name FROM pragma_table_info(?)`, table)
		if err != nil {
			t.Fatal(err)
		}
		cols := map[string]bool{}
		for rows.Next() {
			var c string
			if err := rows.Scan(&c); err != nil {
				t.Fatal(err)
			}
			cols[c] = true
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		if len(cols) == 0 {
			t.Errorf("%s: no such table", table)
			continue
		}
		for c := range cols {
			if c == "id" || c == "created_at" || c == "added_at" || c == "updated_at" {
				continue // not logged as a change (store's diff)
			}
			kind, ok := fields[c]
			if !ok {
				t.Errorf("%s.%s: say how it reads in historyFields (or mark it fieldHidden)", table, c)
				continue
			}
			switch kind {
			case fieldHidden:
			case fieldFlag, fieldStamp:
				need("history.flag." + table + "." + c + ".on")
				need("history.flag." + table + "." + c + ".off")
			case fieldMove:
				need("history." + table + "." + c)
			case fieldDetails:
				for _, k := range passDetails {
					need("history.field." + table + "." + c + "." + k)
				}
			default:
				need("history.field." + table + "." + c)
			}
		}
		if table == "plays" {
			for _, f := range store.PlayFields { // its players', from their own table
				need("history.field.plays." + f)
			}
			need("history.plays.update_of")
		}
		for c := range fields {
			if !cols[c] && !(table == "plays" && slices.Contains(store.PlayFields, c)) {
				t.Errorf("historyFields has %s.%s, which the schema doesn't", table, c)
			}
		}
		for _, op := range historyOps(cols["deleted_at"]) {
			if table == "passes" && op == "insert" {
				for _, st := range store.Statuses {
					need("history.passes.insert." + st)
				}
				continue
			}
			if table == "entry_owned" {
				need("history.entry_owned." + op + ".owned")
				need("history.entry_owned." + op + ".not_owned")
				continue
			}
			need("history." + table + "." + op)
		}
	}
}

// A change reads as words, with values the way the app shows them.
func TestDescribeChange(t *testing.T) {
	t.Parallel()
	p := i18n.For(i18n.Default)
	l := describeChange(p, store.Change{ID: 7, Table: "passes", Op: "update", Undoable: true, Fields: []store.FieldChange{
		{Field: "score", Before: "7", After: "9"},
		{Field: "status", Before: "in_progress", After: "done"},
		{Field: "finished", After: "2026-11-26"},
		{Field: "ongoing", Before: "1", After: "0"},
		{Field: "details", Before: `{"city":"Riverton"}`, After: `{"city":"Lakeport","venue":"The Old Mill"}`},
		{Field: "source_ref", After: "keep:1"},
	}})
	want := []string{"Status: In progress → Done", "Finished: 26 Nov 2026", "Score: 7 → 9",
		"Venue: The Old Mill", "City: Riverton → Lakeport", "No longer ongoing"}
	if l.Text != "Changed a pass" || l.Undo != 7 || strings.Join(l.Details, "|") != strings.Join(want, "|") {
		t.Errorf("got %q %d %q, want %q", l.Text, l.Undo, l.Details, want)
	}
	l = describeChange(p, store.Change{Table: "passes", Op: "insert", Fields: []store.FieldChange{
		{Field: "status", After: "in_progress"}, {Field: "started", After: "2026-11-26"}, {Field: "is_repeat", After: "0"},
	}})
	if l.Text != "Started it" || strings.Join(l.Details, "|") != "Started: 26 Nov 2026" {
		t.Errorf("new pass: %q %q", l.Text, l.Details)
	}
	l = describeChange(p, store.Change{Table: "works", Op: "update", Fields: []store.FieldChange{
		{Field: "custom_genres", Before: `["drama"]`, After: `["science_fiction","comedy"]`}, {Field: "genres", After: `["comedy"]`},
	}})
	if strings.Join(l.Details, "|") != "Genres: Drama → Comedy, Science fiction" {
		t.Errorf("custom genres: %q", l.Details)
	}
	l = describeChange(p, store.Change{Table: "plays", Op: "update", Label: "2026-10-02", Fields: []store.FieldChange{
		{Field: "my_score", Before: "41"}, {Field: "winners", After: `["Sam"]`}, {Field: "players", Before: `["","Alex"]`, After: `["","Alex","Sam"]`},
	}})
	if l.Text != "Changed the play of 2 Oct 2026" || strings.Join(l.Details, "|") != "Players: Me, Alex → Me, Alex, Sam|Won: Sam|My score: removed" {
		t.Errorf("a play's edit: %q %q", l.Text, l.Details)
	}
	l = describeChange(p, store.Change{Table: "plays", Op: "update", Fields: []store.FieldChange{{Field: "players", Before: `["Alex, Sam"]`, After: `["Alex","Sam"]`}}})
	if strings.Join(l.Details, "|") != "Players: “Alex, Sam” → Alex, Sam" {
		t.Errorf("a name with a comma: %q", l.Details)
	}
	// No two lists of names read the same.
	for lang, want := range map[string][]string{
		"en": {"Sam “Ace” Cole, Alex", "“Alex, B.”, “Sam, C.”", "“Alex, B.””, “Sam, C.”", "““Sam”””, Alex"},
		"ca": {"Sam “Ace” Cole, Alex", "«Alex, B.», «Sam, C.»", "«Alex, B.”, “Sam, C.»", "“Sam”, Alex"},
	} {
		p := i18n.For(lang)
		for i, names := range []string{`["Sam “Ace” Cole","Alex"]`, `["Alex, B.","Sam, C."]`, `["Alex, B.”, “Sam, C."]`, `["“Sam”","Alex"]`} {
			if got := fieldValue(p, fieldPlayers, names); got != want[i] {
				t.Errorf("%s, %s: %q, want %q", lang, names, got, want[i])
			}
		}
	}
	l = describeChange(p, store.Change{Table: "plays", Op: "update", Fields: []store.FieldChange{{Field: "my_score", Before: "9007199254740992", After: "9007199254740993"}}})
	if strings.Join(l.Details, "|") != "My score: 9007199254740992 → 9007199254740993" {
		t.Errorf("a long score: %q", l.Details)
	}
	l = describeChange(p, store.Change{Table: "plays", Op: "update", Label: "2026-10-02", Fields: []store.FieldChange{{Field: "date", Before: "2026-10-01", After: "2026-10-02"}}})
	if l.Text != "Changed a play" || strings.Join(l.Details, "|") != "Date: 1 Oct 2026 → 2 Oct 2026" {
		t.Errorf("a play's date changed: %q %q", l.Text, l.Details)
	}
	if l := describeChange(p, store.Change{Table: "plays", Op: "update"}); l.Text != "Changed a play" {
		t.Errorf("an undated play's edit: %q", l.Text)
	}
	if l := describeChange(p, store.Change{Table: "pass_people", Op: "insert", Label: "Alex"}); l.Text != "With Alex" {
		t.Errorf("companion: %q", l.Text)
	}
	if l := describeChange(p, store.Change{Table: "recommendations", Op: "update", Label: "Alex"}); l.Text != "Changed recommendation by Alex" {
		t.Errorf("a recommendation's edit: %q", l.Text)
	}
}

// historyOps are the operations change_log records on a table: soft
// deletes go to the Trash and back, and only then is a row purged.
func historyOps(softDelete bool) []string {
	if softDelete {
		return []string{"insert", "update", "delete", "restore", "purge"}
	}
	return []string{"insert", "delete"}
}
