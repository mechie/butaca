package mcp

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/pid"
)

// seeded returns the path of a database holding the sample data in
// internal/db/testdata (users 1 and 2), and a read-only connection to it.
func seeded(t *testing.T) (string, *sql.DB) {
	t.Helper()
	return seededWith(t, "")
}

// seededWith is seeded with more rows, written by extra.
func seededWith(t *testing.T, extra string) (string, *sql.DB) {
	t.Helper()
	rw, path := dbtest.MigratedFile(t)
	for _, f := range []string{"seed.sql", "seed_steam.sql", "seed_matches.sql"} {
		b, err := os.ReadFile(filepath.Join("..", "db", "testdata", f))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := rw.Exec(string(b)); err != nil {
			t.Fatalf("%s: %v", f, err)
		}
	}
	if extra != "" {
		if _, err := rw.Exec(extra); err != nil {
			t.Fatalf("extra rows: %v", err)
		}
	}
	rw.Close()
	ro, err := db.OpenReadOnly(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ro.Close() })
	return path, ro
}

func library(t *testing.T, d *sql.DB, login string) *Library {
	t.Helper()
	u, err := FindUser(t.Context(), d, login)
	if err != nil {
		t.Fatal(err)
	}
	return &Library{DB: d, User: u}
}

// call runs a tool directly and returns its text, failing the test on a
// tool error unless wantErr.
func call(t *testing.T, l *Library, name, args string, wantErr bool) string {
	t.Helper()
	for _, tool := range l.Tools() {
		if tool.Name == name {
			text, err := tool.Call(t.Context(), json.RawMessage(args))
			if (err != nil) != wantErr {
				t.Fatalf("%s %s: text %q, err %v", name, args, text, err)
			}
			if err != nil {
				return err.Error()
			}
			return text
		}
	}
	t.Fatalf("no tool %s", name)
	return ""
}

func wantLines(t *testing.T, got string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(got, w+"\n") && !strings.HasSuffix(got, w) {
			t.Errorf("missing line %q in:\n%s", w, got)
		}
	}
}

func TestFindUser(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	if u, err := FindUser(t.Context(), d, "ROBIN@example.com"); err != nil || u.ID != 2 || u.DisplayName != "Robin" {
		t.Errorf("by login: %+v %v", u, err)
	}
	if _, err := FindUser(t.Context(), d, "nobody@example.com"); err == nil {
		t.Error("unknown login accepted")
	}
	if _, err := FindUser(t.Context(), d, ""); err == nil || !strings.Contains(err.Error(), "-login") {
		t.Errorf("two users, no login: %v", err)
	}
}

func TestSearchLibrary(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")

	got := call(t, l, "search_library", `{"type":"book"}`, false)
	want := "entry\ttitle\ttype\treleased\tstatus\tscore\tconsumed\tbacklog\tminutes\towned on\n" +
		"3\tA Quiet Engine\tbook\t\tdone\t10\t2021\t\t\t\n" +
		"1\tThe Long Orbit\tbook\t2019\tdone\t9\t2023\t\t\t\n" +
		"2\tSalt and Static\tbook\t2021\tdone\t8\t2024-2026\t\t\t\n" +
		"19\tLanterns at Sea\tbook\t\tdropped\t5\t2024\t\t\t\n" +
		"4 entries.\n"
	if got != want {
		t.Errorf("books:\n%s\nwant:\n%s", got, want)
	}

	got = call(t, l, "search_library", `{"title":"LANTERN","sort":"title"}`, false)
	wantLines(t, got, "4\tHollow Lanterns\tgame\t2020\tdone\t8\t2022-2025\t\t\tsteam", "19\tLanterns at Sea\tbook\t\tdropped\t5\t2024\t\t\t", "2 entries.")
	if strings.Index(got, "Hollow") > strings.Index(got, "Lanterns at Sea") {
		t.Errorf("sort by title:\n%s", got)
	}

	got = call(t, l, "search_library", `{"year":2025,"type":"podcast"}`, false)
	wantLines(t, got, "13\tSmall Hours\tpodcast\t\tdone\t\t2025\t\t\t", "14\tDeep Field\tpodcast\t\tpaused\t\t2025\t\t\t", "2 entries.")

	wantLines(t, call(t, l, "search_library", `{"status":"in_progress","type":"comic"}`, false),
		"10\tIron Garden\tcomic\t\tin_progress (ongoing)\t\t2022-2025\t\t\t")
	wantLines(t, call(t, l, "search_library", `{"in_backlog":true}`, false), "16\tQuiet Valley\tgame\t\tnone\t\t\tyes\t\t", "2 entries.")
	wantLines(t, call(t, l, "search_library", `{"status":"none","in_backlog":false}`, false), "11\tHarbor Lights\tboard_game\t\tnone\t7\t2025-2026\t\t\t")
	wantLines(t, call(t, l, "search_library", `{"tag":"Comfort"}`, false), "1\tThe Long Orbit\tbook\t2019\tdone\t9\t2023\t\t\t", "1 entries.")
	wantLines(t, call(t, l, "search_library", `{"min_score":9}`, false), "3 entries.")
	// Lengths: a film's runtime, a show's aired episodes in all. One being
	// watched counts in this year too.
	paperMoons := fmt.Sprintf("6\tPaper Moons\tshow\t2022\tin_progress\t8\t2024-%d\t\t175\t", time.Now().Year())
	wantLines(t, call(t, l, "search_library", `{"sort":"length","limit":2}`, false),
		"9\tNorthbound\tmovie\t2024\tdone\t6\t2024\t\t132\t", paperMoons)
	wantLines(t, call(t, l, "search_library", `{"max_minutes":150}`, false), "1 entries.")
	call(t, l, "search_library", `{"max_minutes":-1}`, true)
	wantLines(t, call(t, l, "search_library", `{"title":"orbit lóng"}`, false), "1\tThe Long Orbit\tbook\t2019\tdone\t9\t2023\t\t\t", "1 entries.")
	if got := call(t, l, "search_library", `{"title":"100%_"}`, false); got != "No entries match." {
		t.Errorf("wildcards not escaped: %q", got)
	}
	// The row limit.
	got = call(t, l, "search_library", `{"limit":2}`, false)
	if n := strings.Count(got, "\n"); n != 4 || !strings.HasSuffix(got, "First 2 of 16 entries; narrow the filters or raise limit.\n") {
		t.Errorf("limit 2:\n%s", got)
	}
	for _, args := range []string{`{"type":"novel"}`, `{"limit":501}`, `{"limit":-1}`, `{"sort":"rating"}`, `{"titel":"x"}`, `{"year":"2024"}`} { // typos:ignore-line (a misspelt argument)
		call(t, l, "search_library", args, true)
	}
}

func TestEntry(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")

	got := call(t, l, "entry", `{"id":12}`, false)
	want := "The Glass Opera (live_event), entry 12\nstatus: done\nscore: 9\npasses: 1\nadded: "
	if !strings.HasPrefix(got, want) {
		t.Errorf("got:\n%s\nwant prefix:\n%s", got, want)
	}
	wantLines(t, got, "11\t\tdone\t2025-05-03\t2025-05-03\t9\t\tcity=Lisbon; venue=Teatro Azul\t")

	got = call(t, l, "entry", `{"title":"paper moons"}`, false)
	wantLines(t, got, "Paper Moons (show, 2022), entry 6", "seasons done: 1 of 2",
		"7\t1\tdone\t2024-01\t2024-03\t8\tSam\t\t", "8\t2\tin_progress\t2024-10\t\t\tSam\t\t")
	wantLines(t, got, "episodes: 4 of 5 out", "minutes: 175 aired",
		"1\tPaper Moons S1\t2022\t2\t95", "2\tPaper Moons S2\t2024\t2 of 3 out\t80")
	wantLines(t, call(t, l, "entry", `{"id":9}`, false), "minutes: 132")

	got = call(t, l, "entry", `{"title":"Salt and Static"}`, false)
	wantLines(t, got, "recommended by: a podcast episode",
		"2\t\tdone\t2024\t2024\t7\t\tformat=audio\t", "3\t\tdone\t2026-01\t2026-02\t8\t\tformat=ebook\t")
	wantLines(t, call(t, l, "entry", `{"id":4}`, false), "recommended by: Sam", "5\t\tdone\t2022\t2025\t8\t\tplatform=PC; completion=100%; hours=62.5\t")
	wantLines(t, call(t, l, "entry", `{"id":10}`, false), "also counted in: 2024, 2025")
	wantLines(t, call(t, l, "entry", `{"id":11}`, false), "plays: 4 (2025-12-01-2026-03-01)")
	wantLines(t, call(t, l, "entry", `{"id":1}`, false), "tags: comfort", "recommended by: Jordan")

	_, declined := seededWith(t, `UPDATE passes SET score = NULL, score_declined = 1 WHERE id = 11`)
	wantLines(t, call(t, library(t, declined, "alex@example.com"), "entry", `{"id":12}`, false),
		"11\t\tdone\t2025-05-03\t2025-05-03\tno score\t\tcity=Lisbon; venue=Teatro Azul\t")
	_, declined = seededWith(t, `UPDATE library_entries SET score = NULL, score_declined = 1 WHERE id = 11`)
	wantLines(t, call(t, library(t, declined, "alex@example.com"), "entry", `{"id":11}`, false), "score: no score")
	_, film := seededWith(t, `UPDATE library_entries SET score_declined = 1 WHERE id = 9`)
	wantLines(t, call(t, library(t, film, "alex@example.com"), "entry", `{"id":9}`, false), "score: 6")
	_, unratedFilm := seededWith(t, `UPDATE library_entries SET score_declined = 1 WHERE id = 9; UPDATE passes SET score = NULL WHERE entry_id = 9`)
	if got := call(t, library(t, unratedFilm, "alex@example.com"), "entry", `{"id":9}`, false); strings.Contains(got, "score: ") {
		t.Errorf("a film not rated yet has a score line:\n%s", got)
	}
	_, logged := seededWith(t, `UPDATE library_entries SET score = NULL, score_declined = 1 WHERE id = 11;
		INSERT INTO passes (entry_id, status, score) VALUES (11, 'done', 4)`)
	wantLines(t, call(t, library(t, logged, "alex@example.com"), "entry", `{"id":11}`, false), "score: 4")
	_, unrated := seededWith(t, `UPDATE library_entries SET score = NULL WHERE id = 11`)
	if got := call(t, library(t, unrated, "alex@example.com"), "entry", `{"id":11}`, false); strings.Contains(got, "score: ") {
		t.Errorf("a game not rated yet has a score line:\n%s", got)
	}

	got = call(t, l, "entry", `{"title":"lantern"}`, false)
	wantLines(t, got, "No entry is titled exactly that; the closest:", "Several entries match; call entry again with an id.", "4\tHollow Lanterns\tgame\t2020", "19\tLanterns at Sea\tbook\t")

	call(t, l, "entry", `{}`, true)
	call(t, l, "entry", `{"title":"Nothing Like It"}`, true)
	if got := call(t, l, "entry", `{"title":"long órbit"}`, false); !strings.HasPrefix(got, "No entry is titled exactly that; this is the closest. Check it's the one meant.\nThe Long Orbit (book, 2019), entry 1\n") {
		t.Errorf("without its article, with an accent:\n%s", got)
	}
	_, original := seededWith(t, `UPDATE works SET original_title = 'Lunas de Papel' WHERE title = 'Paper Moons'`)
	const closest = "No entry is titled exactly that; this is the closest. Check it's the one meant.\n"
	for title, note := range map[string]string{"paper MOONS": "", "pàper moons": closest, "Paper Moons³": closest, "LUNAS de Papel": "", "lunas de papél": closest} {
		if got := call(t, library(t, original, "alex@example.com"), "entry", `{"title":"`+title+`"}`, false); !strings.HasPrefix(got, note+"Paper Moons (show") {
			t.Errorf("%s, the same title:\n%s", title, got)
		}
	}
	// Capitals of any alphabet, and an accent tells two titles apart.
	_, accented := seededWith(t, `UPDATE works SET title = 'Ànima' WHERE id = 1; UPDATE works SET title = 'Anima' WHERE id = 2`)
	for title, want := range map[string]string{"ànima": "Ànima (book, 2019), entry 1\n", "ANIMA": "Anima (book, 2021), entry 2\n"} {
		if got := call(t, library(t, accented, "alex@example.com"), "entry", `{"title":"`+title+`"}`, false); !strings.HasPrefix(got, want) {
			t.Errorf("%s:\n%s", title, got)
		}
	}
	_, twice := seededWith(t, `UPDATE works SET title = 'Twice Told' WHERE id IN (1, 2)`)
	if got := call(t, library(t, twice, "alex@example.com"), "entry", `{"title":"twice told"}`, false); !strings.HasPrefix(got, "Several entries match") {
		t.Errorf("two titled exactly so:\n%s", got)
	}
	// One title with the words apart isn't taken for the one asked for.
	call(t, l, "entry", `{"title":"orbit long"}`, true)
	// Robin's entry, by id: not Alex's.
	call(t, l, "entry", `{"id":18}`, true)
}

func TestYearSummary(t *testing.T) {
	t.Parallel()
	path, d := seeded(t)
	l := library(t, d, "alex@example.com")

	got := call(t, l, "year_summary", `{"year":2024,"type":"book"}`, false)
	// The Long Orbit is ranked in 2024 but isn't in that year: not shown,
	// and it takes no place. Salt and Static has 2024's score, not 2026's.
	want := "2024: 2 entries.\n" +
		"book: 2 (done 1, dropped 1), average score 6.0 of 2 scored\n" +
		"\nbook:\nrank\tentry\ttitle\tstatus\tscore\tfinished\n" +
		"1\t2\tSalt and Static\tdone\t7\t2024\n" +
		"2\t19\tLanterns at Sea\tdropped\t5\t\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}

	// Season 1 of Paper Moons, finished in 2024: its episodes' runtimes.
	wantLines(t, call(t, l, "year_summary", `{"year":2024}`, false),
		"watched movie: 132 minutes (done passes of known length)", "watched show: 95 minutes, 2 episodes (done passes of known length)")
	// Its runtimes unknown, its episodes still count.
	rw, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	if _, err := rw.Exec(`UPDATE works SET minutes = NULL WHERE parent_id IS NOT NULL AND minutes = 95`); err != nil {
		t.Fatal(err)
	}
	wantLines(t, call(t, l, "year_summary", `{"year":2024,"type":"show"}`, false), "watched show: 2 episodes (done passes of known length)")
	// Pages read: Hardcover's page counts, on the books' done passes but
	// not their audiobooks.
	if _, err := rw.Exec(`UPDATE works SET metadata = json('{"books":[{"pages":280}]}') WHERE title = 'Salt and Static'`); err != nil {
		t.Fatal(err)
	}
	wantLines(t, call(t, l, "year_summary", `{"year":2026,"type":"book"}`, false), "read book: 280 pages (1 of 1 done passes have a page count)")
	// Its 2024 pass was listened to: no pages.
	if got := call(t, l, "year_summary", `{"year":2024,"type":"book"}`, false); strings.Contains(got, "read book") {
		t.Errorf("pages read on an audiobook: %s", got)
	}
	// Nor is a pass whose format is spelled out.
	if _, err := rw.Exec(`UPDATE passes SET format = 'audiobook' WHERE id = 3`); err != nil {
		t.Fatal(err)
	}
	if got := call(t, l, "year_summary", `{"year":2026,"type":"book"}`, false); strings.Contains(got, "read book") {
		t.Errorf("pages read on an audiobook: %s", got)
	}
	if got := call(t, l, "year_summary", `{"year":2024,"type":"movie"}`, false); strings.Contains(got, "read book") {
		t.Errorf("pages read on movies: %s", got)
	}
	got = call(t, l, "year_summary", `{"year":2026}`, false)
	wantLines(t, got, "\t11\tHarbor Lights\tnone\t7\t3 plays", "\t2\tSalt and Static\tdone\t8\t2026-02")
	if got := call(t, l, "year_summary", `{"year":1990}`, false); got != "Nothing recorded in 1990." {
		t.Errorf("empty year: %q", got)
	}
	call(t, l, "year_summary", `{}`, true)
	call(t, l, "year_summary", `{"year":2024,"type":"books"}`, true)
}

// notExactly is what person says first when no name or alias is written
// as the one given.
const notExactly = "Nobody is called exactly that; the closest:\n\n"

func TestPerson(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")

	got := call(t, l, "person", `{"name":"s"}`, false) // an alias
	want := "Sam (person 1)\naliases: S\n" +
		"recommended: 2, average score 7.0 of 2 scored\n" +
		"entry\ttitle\ttype\tstatus\tscore\n" +
		"4\tHollow Lanterns\tgame\tdone\t8\n" +
		"9\tNorthbound\tmovie\tdone\t6\n" +
		"with them: 2\n" +
		"entry\ttitle\ttype\tscore\tyears\n" +
		"6\tPaper Moons\tshow\t8\t"
	if !strings.HasPrefix(got, want) {
		t.Errorf("got:\n%s\nwant prefix:\n%s", got, want)
	}
	wantLines(t, got, "9\tNorthbound\tmovie\t6\t2024", "board game plays together: 2 (they won 1)")

	// Question 6: watched with Sam in 2024, movies and shows.
	got = call(t, l, "person", `{"name":"Sam","year":2024,"type":"movie"}`, false)
	wantLines(t, got, "with them in 2024: 1", "9\tNorthbound\tmovie\t6\t2024")

	got = call(t, l, "person", `{"name":"crew"}`, false) // a group
	if !strings.HasPrefix(got, "Jordan (person 2)\naliases: crew\n") || !strings.Contains(got, "\nRiley (person 3)\naliases: crew\n") {
		t.Errorf("group:\n%s", got)
	}
	got = call(t, l, "person", `{"name":"réw"}`, false) // part of its alias
	if !strings.HasPrefix(got, notExactly+"Jordan (person 2)\naliases: crew\n") || !strings.Contains(got, "\nRiley (person 3)\naliases: crew\n") {
		t.Errorf("part of an alias:\n%s", got)
	}
	call(t, l, "person", `{"name":"ew cr"}`, true)
	// Someone named so, before a group whose alias has the name in it.
	_, crewed := seededWith(t, `INSERT INTO person_aliases (user_id, alias, person_id) VALUES (1, 'Sam''s table', 2), (1, 'Sam''s table', 3), (1, 'Rí', 2)`)
	for name, want := range map[string]string{"sa": notExactly + "Sam (person 1)\n", "ri": notExactly + "Jordan (person 2)\n", "table": notExactly + "Jordan (person 2)\n"} {
		got := call(t, library(t, crewed, "alex@example.com"), "person", `{"name":"`+name+`"}`, false)
		if !strings.HasPrefix(got, want) || name != "table" && strings.Count(got, " (person ") != 1 {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	got = call(t, l, "person", `{"name":"SÁM"}`, false)
	if !strings.HasPrefix(got, notExactly+"Sam (person 1)\n") || strings.Contains(got, "(person 4)") {
		t.Errorf("with an accent:\n%s", got)
	}
	// A name is one however its capitals are typed, accents apart.
	_, accented := seededWith(t, `INSERT INTO people (id, user_id, name) VALUES (10, 1, 'Àngel'), (11, 1, 'Angel');
		INSERT INTO person_aliases (user_id, alias, person_id) VALUES (1, 'Família', 10)`)
	for name, want := range map[string]string{"àngel": "Àngel (person 10)\n", "ANGEL": "Angel (person 11)\n", "FAMÍLIA": "Àngel (person 10)\n"} {
		got := call(t, library(t, accented, "alex@example.com"), "person", `{"name":"`+name+`"}`, false)
		if !strings.HasPrefix(got, want) || strings.Count(got, " (person ") != 1 {
			t.Errorf("%s:\n%s", name, got)
		}
	}
	got = call(t, l, "person", `{"name":"Nobody"}`, true)
	if !strings.Contains(got, "known people: Jordan, Riley, Sam") {
		t.Errorf("unknown person: %s", got)
	}
	call(t, l, "person", `{}`, true)
}

func TestBacklog(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")
	got := call(t, l, "backlog", `{"type":"game"}`, false)
	lines := strings.Split(got, "\n")
	if len(lines) != 5 || lines[0] != "#\tentry\ttitle\ttype\treleased\tstatus\trecommended by\tadded\tminutes\towned on" ||
		!strings.HasPrefix(lines[1], "1\t16\tQuiet Valley\tgame\t\t\t\t") ||
		!strings.HasPrefix(lines[2], "2\t15\tStarfall Tactics\tgame\t\t\t\t") ||
		lines[3] != "2 in the backlog." {
		t.Errorf("backlog:\n%s", got)
	}
	if got := call(t, l, "backlog", `{"type":"book"}`, false); got != "Nothing in the backlog matches." {
		t.Errorf("book backlog: %q", got)
	}
	wantLines(t, call(t, l, "backlog", `{"limit":1}`, false), "First 1 of 2 in the backlog; narrow the filters or raise limit.")
	// Games have no length: none fits a limit on it.
	if got := call(t, l, "backlog", `{"max_minutes":90}`, false); got != "Nothing in the backlog matches." {
		t.Errorf("backlog under 90 minutes: %q", got)
	}
	call(t, l, "backlog", `{"max_minutes":-5}`, true)

	// As the app's Fits tonight: a show fits by its usual episode (Paper
	// Moons' 175 minutes are 4 episodes), a film whole.
	const both = `UPDATE library_entries SET in_backlog = 1, backlog_rank = 'z' || id WHERE id IN (6, 9)`
	_, d = seededWith(t, both)
	l = library(t, d, "alex@example.com")
	for _, c := range []struct {
		max  string
		want []string
	}{{"132", []string{"44", "132"}}, {"131", []string{"44"}}, {"44", []string{"44"}}, {"43", nil}} {
		var got []string
		for _, line := range strings.Split(call(t, l, "backlog", `{"max_minutes":`+c.max+`}`, false), "\n") {
			if f := strings.Split(line, "\t"); len(f) == 10 && f[0] != "#" {
				got = append(got, f[8])
			}
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("what fits in %s minutes takes %v, want %v", c.max, got, c.want)
		}
	}
	// What isn't out yet doesn't fit, but is listed without a limit.
	_, d = seededWith(t, both+`; UPDATE works SET release_date = date('now', '+2 days') WHERE title = 'Northbound'`)
	l = library(t, d, "alex@example.com")
	if got := call(t, l, "backlog", `{"max_minutes":132}`, false); strings.Contains(got, "Northbound") || !strings.Contains(got, "Paper Moons") {
		t.Errorf("fits with a film to come: %s", got)
	}
	if got := call(t, l, "backlog", `{}`, false); !strings.Contains(got, "Northbound") {
		t.Errorf("the backlog lacks a film to come: %s", got)
	}
}

// The task tools never show another user's rows: Robin shares works and a
// person's name with Alex.
func TestUserScoping(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "robin@example.com")
	if got := call(t, l, "search_library", `{}`, false); got != "entry\ttitle\ttype\treleased\tstatus\tscore\tconsumed\tbacklog\tminutes\towned on\n18\tNorthbound\tmovie\t2024\tdone\t2\t2024\t\t132\t\n1 entries.\n" {
		t.Errorf("search:\n%s", got)
	}
	got := call(t, l, "year_summary", `{"year":2024}`, false)
	wantLines(t, got, "2024: 1 entries.", "1\t18\tNorthbound\tdone\t2\t2024-07")
	got = call(t, l, "person", `{"name":"Sam"}`, false)
	if !strings.HasPrefix(got, "Sam (person 4)\n") || strings.Contains(got, "Hollow Lanterns") || strings.Contains(got, "person 1") {
		t.Errorf("person:\n%s", got)
	}
	call(t, l, "person", `{"name":"Jordan"}`, true)
	call(t, l, "entry", `{"id":12}`, true)
	call(t, l, "entry", `{"title":"Paper Moons"}`, true)
	if got := call(t, l, "backlog", `{}`, false); got != "The backlog is empty." {
		t.Errorf("backlog: %q", got)
	}
	if got := call(t, l, "schema", `{}`, false); !strings.HasPrefix(got, "Your user_id is 2:") {
		t.Errorf("schema: %.80s", got)
	}
	for _, tool := range l.Tools() {
		if tool.Name == "query" && !strings.Contains(tool.Description, "user_id = 2") {
			t.Errorf("query description: %s", tool.Description)
		}
	}
}

func TestQuery(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")

	got := call(t, l, "query", `{"sql":"SELECT title, score, NULL AS n, x'0a' AS b FROM v_library WHERE user_id = 1 AND type = 'book' ORDER BY title"}`, false)
	want := "title\tscore\tn\tb\n" +
		"A Quiet Engine\t10\tNULL\tx'0a'\n" +
		"Lanterns at Sea\t5\tNULL\tx'0a'\n" +
		"Salt and Static\t8\tNULL\tx'0a'\n" +
		"The Long Orbit\t9\tNULL\tx'0a'\n" +
		"(4 rows)\n"
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	// Newlines and tabs stay inside their cell.
	if got := call(t, l, "query", `{"sql":"SELECT 'a' || char(10) || 'b' || char(9) || 'c'"}`, false); !strings.Contains(got, "\na\\nb\\tc\n") {
		t.Errorf("escaping: %q", got)
	}
	if got := call(t, l, "query", `{"sql":"SELECT 1 +\n\t2, 3 AS three"}`, false); got != `1 +\n\t2`+"\tthree\n3\t3\n(1 rows)\n" {
		t.Errorf("escaping a column name: %q", got)
	}
	wantLines(t, call(t, l, "query", `{"sql":"PRAGMA table_info(works)"}`, false), "2\ttitle\tTEXT\t1\tNULL\t0")

	// Row limits: the default, an explicit one, and the cap.
	count := `{"sql":"WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 5000) SELECT x FROM c"`
	got = call(t, l, "query", count+`}`, false)
	if !strings.HasSuffix(got, "\n100\n(first 100 rows; more exist: narrow the query or raise limit)\n") {
		t.Errorf("default limit: %.200s", got[len(got)-200:])
	}
	got = call(t, l, "query", count+`,"limit":3}`, false)
	if got != "x\n1\n2\n3\n(first 3 rows; more exist: narrow the query or raise limit)\n" {
		t.Errorf("limit 3: %q", got)
	}
	call(t, l, "query", count+`,"limit":1001}`, true)
	call(t, l, "query", `{"sql":"  "}`, true)

	// Long cells are cut, and a large result stops early.
	got = call(t, l, "query", `{"sql":"WITH RECURSIVE c(x) AS (SELECT 1 UNION ALL SELECT x + 1 FROM c WHERE x < 1000) SELECT x, printf('%.3000c', 'a') FROM c","limit":1000}`, false)
	if !strings.Contains(got, "…[+1000 chars]\n") || !strings.Contains(got, "rows: output too large") || len(got) > maxOutput+2*maxSQLCell+200 {
		t.Errorf("large output: %d bytes, ends %q", len(got), got[len(got)-100:])
	}
	call(t, l, "query", `{"sql":"SELECT * FROM no_such_table"}`, true)
}

// Nothing reaching the query tool can write to the database, change its
// settings or reach another file.
func TestQueryReadOnly(t *testing.T) {
	t.Parallel()
	path, d := seeded(t)
	l := library(t, d, "alex@example.com")
	dir := filepath.Dir(path)
	other := filepath.Join(dir, "other.db")
	for _, q := range []string{
		`INSERT INTO users (display_name, auth_subject) VALUES ('x', 'x@example.com')`,
		`UPDATE passes SET score = 1`,
		`DELETE FROM users`,
		`REPLACE INTO tags (id, user_id, name) VALUES (1, 1, 'x')`,
		`CREATE TABLE t (x)`,
		`CREATE TEMP TABLE t (x)`,
		`CREATE TEMP VIEW v AS SELECT 1`,
		`DROP VIEW v_library`,
		`ALTER TABLE works ADD COLUMN x`,
		`ATTACH DATABASE '` + other + `' AS x`,
		`ATTACH ':memory:' AS m`,
		`DETACH DATABASE main`,
		`VACUUM`,
		`VACUUM INTO '` + other + `'`,
		`REINDEX`,
		`ANALYZE`,
		`PRAGMA query_only = 0`,
		`PRAGMA query_only = OFF`,
		`PRAGMA journal_mode = DELETE`,
		`PRAGMA user_version = 99`,
		`PRAGMA foreign_keys = 0`,
		`PRAGMA writable_schema = 1`,
		`PRAGMA wal_checkpoint`,
		`PRAGMA optimize`,
		`SELECT 1; DELETE FROM users`,
		`WITH x AS (SELECT 1) DELETE FROM users`,
		`SELECT load_extension('x')`,
	} {
		raw, _ := json.Marshal(map[string]string{"sql": q})
		call(t, l, "query", string(raw), true)
	}
	if _, err := os.Stat(other); !os.IsNotExist(err) {
		t.Errorf("a file was created: %v", err)
	}
	rw, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer rw.Close()
	var users, scored, version int
	var journal string
	if err := rw.QueryRow(`SELECT (SELECT count(*) FROM users), (SELECT count(*) FROM passes WHERE score = 1), (SELECT user_version FROM pragma_user_version), (SELECT journal_mode FROM pragma_journal_mode)`).
		Scan(&users, &scored, &version, &journal); err != nil {
		t.Fatal(err)
	}
	if users != 2 || scored != 0 || version == 99 || journal != "wal" {
		t.Errorf("database changed: users %d, passes scored 1: %d, user_version %d, journal %s", users, scored, version, journal)
	}
	got := call(t, l, "query", `{"sql":"DELETE FROM users"}`, true)
	if !strings.HasPrefix(got, "refused: this connection only reads") {
		t.Errorf("refusal message: %s", got)
	}
}

// The library over the protocol, end to end.
func TestLibraryServer(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	srv := library(t, d, "alex@example.com").NewServer("test")
	srv.Log = slog.New(slog.DiscardHandler)
	ask := func(line string) string {
		var out strings.Builder
		if err := srv.Serve(t.Context(), strings.NewReader(line+"\n"), &out); err != nil {
			t.Fatal(err)
		}
		return out.String()
	}
	r := ask(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	if !strings.Contains(r, `user_id = 1`) {
		t.Errorf("instructions: %s", r)
	}
	r = ask(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	for _, name := range []string{"search_library", "entry", "year_summary", "person", "backlog", "schema", "query"} {
		if !strings.Contains(r, `"name":"`+name+`"`) {
			t.Errorf("tools/list lacks %s", name)
		}
	}
	r = ask(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"backlog","arguments":{"limit":1}}}`)
	if !strings.Contains(r, `Quiet Valley`) || strings.Contains(r, `isError`) {
		t.Errorf("backlog call: %s", r)
	}
	r = ask(`{"jsonrpc":"2.0","id":4,"method":"resources/read","params":{"uri":"butaca://docs/schema.md"}}`)
	if !strings.Contains(r, `# Schema`) {
		t.Errorf("schema resource: %.200s", r)
	}
}

// TestTitlesInUserLanguage: titles follow the user's language setting,
// and a title in any language finds the entry.
func TestTitlesInUserLanguage(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")
	if l.User.Lang != "" {
		t.Fatalf("lang %q", l.User.Lang)
	}
	// In English, the canonical title; the Catalan one still finds it.
	wantLines(t, call(t, l, "search_library", `{"title":"rumb"}`, false), "9\tNorthbound\tmovie\t2024\tdone\t6\t2024\t\t132\t", "1 entries.")
	got := call(t, l, "entry", `{"title":"Rumb al Nord"}`, false)
	if !strings.HasPrefix(got, "Northbound (movie, 2024), entry 9\n") || strings.Contains(got, "title in English") {
		t.Errorf("English entry:\n%s", got)
	}

	l.User.Lang = "ca"
	wantLines(t, call(t, l, "search_library", `{"title":"north"}`, false), "9\tRumb al Nord\tmovie\t2024\tdone\t6\t2024\t\t132\t")
	got = call(t, l, "entry", `{"id":9}`, false)
	if !strings.HasPrefix(got, "Rumb al Nord (movie, 2024), entry 9\n") {
		t.Errorf("Catalan entry:\n%s", got)
	}
	wantLines(t, got, "title in English: Northbound")
	wantLines(t, call(t, l, "year_summary", `{"year":2024,"type":"movie"}`, false), "\t9\tRumb al Nord\tdone\t6\t2024-06-14")
	// A language Butaca doesn't have: the canonical title.
	l.User.Lang = "xx"
	wantLines(t, call(t, l, "search_library", `{"title":"rumb"}`, false), "9\tNorthbound\tmovie\t2024\tdone\t6\t2024\t\t132\t")
}

// TestOpaqueIDs: with a codec (remote MCP), the tools show and take
// opaque IDs, and a plain row ID is refused.
func TestOpaqueIDs(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")
	ids, err := pid.Load(t.Context(), d)
	if err != nil {
		t.Fatal(err)
	}
	l.IDs = ids
	opera := ids.Encode(12)

	wantLines(t, call(t, l, "search_library", `{"title":"glass opera"}`, false), opera+"\tThe Glass Opera\tlive_event\t\tdone\t9\t2025\t\t\t")
	got := call(t, l, "entry", `{"id":"`+opera+`"}`, false)
	if want := "The Glass Opera (live_event), entry " + opera + "\n"; !strings.HasPrefix(got, want) {
		t.Errorf("got:\n%s\nwant prefix:\n%s", got, want)
	}
	wantLines(t, got, ids.Encode(11)+"\t\tdone\t2025-05-03\t2025-05-03\t9\t\tcity=Lisbon; venue=Teatro Azul\t")
	call(t, l, "entry", `{"id":12}`, true)
	call(t, l, "entry", `{"id":"12"}`, true)
	// Robin's entry, by its opaque id: still not Alex's.
	call(t, l, "entry", `{"id":"`+ids.Encode(18)+`"}`, true)
}

func TestScanByName(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	q := `SELECT 'a' AS entry_id, NULL AS title`
	got, err := scan[struct{ Title, EntryID string }](t.Context(), d, q)
	if err != nil || len(got) != 1 || got[0].EntryID != "a" || got[0].Title != "" {
		t.Errorf("got %+v, %v", got, err)
	}
	if _, err := scan[struct{ EntryID string }](t.Context(), d, q); err == nil {
		t.Error("a column without a field: no error")
	}
	if _, err := scan[struct{ EntryID, Title, Type string }](t.Context(), d, q); err == nil {
		t.Error("a field without a column: no error")
	}
	if _, err := scan[struct{ EntryID, Type string }](t.Context(), d, q); err == nil {
		t.Error("a column matching no field: no error")
	}
}
