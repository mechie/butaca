package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/kit/mcp"
)

// edgeRows adds to the seed what its rows don't show: a title that is
// part of 20 others, a show with no seasons or passes, a season whose
// episode total is unknown, a repeat pass, a dated recommendation with a
// note, a collection, a movie with episodes but no runtime, and people
// in the hundreds (101 for Alex, 100 for Robin).
const edgeRows = `
INSERT INTO works (id, type, title, parent_id, sort_index, release_date, is_custom) VALUES
  (100, 'show',  'Twin Echo',      NULL, NULL, NULL, 1),
  (121, 'show',  'Night Ferry',    NULL, NULL, NULL, 1),
  (122, 'show',  'Night Ferry S1', 121,  1,    NULL, 1),
  (123, 'movie', 'Short Reel',     NULL, NULL, NULL, 1);
-- Lengths come from provider data by trigger; set them as a fetch would
-- have, and the movie's episodes as no provider sends them.
UPDATE works SET aired_episodes = 5 WHERE id = 122;
UPDATE works SET aired_episodes = 1 WHERE id = 123;
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20)
INSERT INTO works (id, type, title, is_custom) SELECT 100 + i, 'book', printf('Twin Echo A%02d', i), 1 FROM n;
INSERT INTO library_entries (id, user_id, work_id) SELECT id, 1, id FROM works WHERE id BETWEEN 100 AND 121 OR id = 123;
INSERT INTO passes (id, entry_id, season_work_id, status, ongoing, started, finished, is_repeat) VALUES
  (100, 121, 122,  'done', 0, '2018-01', '2018-02', 1),
  (101, 123, NULL, 'done', 0, '2018-03', '2018-03', 0);
INSERT INTO recommendations (entry_id, person_id, date, note) VALUES (121, 1, '2026-11', 'at dinner');
INSERT INTO collections (id, user_id, name, kind) VALUES (100, 1, 'Ferry Tales', 'series');
INSERT INTO collection_works (collection_id, work_id, position) VALUES (100, 121, 1);
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 99)
INSERT INTO people (id, user_id, name) SELECT
  CASE WHEN i <= 11 THEN 199 + i ELSE 300 + i END, 1,
  CASE WHEN i <= 5 THEN 'Fivefold ' || i WHEN i <= 11 THEN 'Sixfold ' || (i - 5) ELSE printf('Guest %03d', i) END
  FROM n WHERE i <= 98;
WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 99)
INSERT INTO people (id, user_id, name) SELECT 400 + i, 2, printf('Visitor %03d', i) FROM n;
`

func TestEntryEdges(t *testing.T) {
	t.Parallel()
	_, d := seededWith(t, edgeRows)
	l := library(t, d, "alex@example.com")

	// An exact title wins over the 20 longer ones that contain it.
	got := call(t, l, "entry", `{"title":"twin echo"}`, false)
	if !strings.HasPrefix(got, "Twin Echo (show), entry 100\n") {
		t.Errorf("exact title:\n%s", got)
	}
	// A show with no seasons or passes lists neither.
	if strings.Contains(got, "seasons:\n") || strings.Contains(got, "passes:\n") || strings.Contains(got, "collections:") {
		t.Errorf("empty sections listed:\n%s", got)
	}

	// 20 matches are all listed; a 21st says more match.
	got = call(t, l, "entry", `{"title":"Echo A"}`, false)
	if n := strings.Count(got, "\tbook\t"); n != 20 || strings.Contains(got, "More match") {
		t.Errorf("20 matches (%d rows):\n%s", n, got)
	}
	got = call(t, l, "entry", `{"title":"Twin Ech"}`, false)
	if n := strings.Count(got, "\tbook\t") + strings.Count(got, "\tshow\t"); n != 20 || !strings.HasSuffix(got, "More match; use a longer title.\n") {
		t.Errorf("21 matches (%d rows):\n%s", n, got)
	}

	got = call(t, l, "entry", `{"id":121}`, false)
	wantLines(t, got, "recommended by: Sam (2026-11; at dinner)", "collections: Ferry Tales (series)",
		"1\tNight Ferry S1\t\t5 out\t")
	if !strings.Contains(got, "\tdone (repeat)\t") {
		t.Errorf("repeat pass:\n%s", got)
	}
}

func TestYearSummaryEdges(t *testing.T) {
	t.Parallel()
	_, d := seededWith(t, edgeRows)
	l := library(t, d, "alex@example.com")

	// A movie with episodes but no runtime has no length to add up, and
	// no group's score is averaged when nothing in it is scored.
	got := call(t, l, "year_summary", `{"year":2018}`, false)
	wantLines(t, got, "2018: 2 entries.", "watched show: 5 episodes (done passes of known length)")
	if strings.Contains(got, "watched movie") || strings.Contains(got, "average score") {
		t.Errorf("2018:\n%s", got)
	}

	for _, year := range []int{1000, 2999} {
		if got := call(t, l, "year_summary", fmt.Sprintf(`{"year":%d}`, year), false); got != fmt.Sprintf("Nothing recorded in %d.", year) {
			t.Errorf("year %d: %q", year, got)
		}
	}
	for _, year := range []int{999, 3000} {
		call(t, l, "year_summary", fmt.Sprintf(`{"year":%d}`, year), true)
	}
}

func TestPersonEdges(t *testing.T) {
	t.Parallel()
	_, d := seededWith(t, edgeRows)
	alex := library(t, d, "alex@example.com")

	// Someone with no aliases, notes, recommendations or passes together.
	if got := call(t, alex, "person", `{"name":"Fivefold 1"}`, false); got != "Fivefold 1 (person 200)\nrecommended: 0\nwith them: 0\n" {
		t.Errorf("bare person:\n%q", got)
	}
	// Part of a name finds them.
	if got := call(t, alex, "person", `{"name":"ivefold 3"}`, false); !strings.HasPrefix(got, notExactly+"Fivefold 3 (person 202)\n") {
		t.Errorf("part of a name:\n%s", got)
	}
	// Five matches are all shown; a sixth is cut and said.
	got := call(t, alex, "person", `{"name":"Fivefold"}`, false)
	if n := strings.Count(got, "(person "); n != 5 || strings.Contains(got, "people match") {
		t.Errorf("5 matches (%d shown):\n%s", n, got)
	}
	got = call(t, alex, "person", `{"name":"Sixfold"}`, false)
	if n := strings.Count(got, "(person "); n != 5 || !strings.HasPrefix(got, notExactly+"6 people match; showing the first 5. Use a full name.\n\n") {
		t.Errorf("6 matches (%d shown):\n%s", n, got)
	}

	// Up to 100 known people are all named; past that, the list says so.
	got = call(t, alex, "person", `{"name":"Nobody"}`, true)
	if strings.Count(got, ", ") != 100 || !strings.HasSuffix(got, ", …") {
		t.Errorf("101 known people: %s", got)
	}
	got = call(t, library(t, d, "robin@example.com"), "person", `{"name":"Nobody"}`, true)
	if strings.Count(got, ", ") != 99 || !strings.HasSuffix(got, "Visitor 099") {
		t.Errorf("100 known people: %s", got)
	}
}

func TestQueryOutputLimit(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")
	// A 400-byte header and rows of 1000 bytes: after 102 rows the output
	// is exactly maxOutput, which isn't over it, so the 103rd is shown.
	sql := `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 103) ` +
		`SELECT substr(hex(zeroblob(500)), 1, 999) AS ` + strings.Repeat("c", 399) + ` FROM n`
	args, _ := json.Marshal(map[string]any{"sql": sql, "limit": 200})
	if got := call(t, l, "query", string(args), false); !strings.HasSuffix(got, "\n(103 rows)\n") {
		t.Errorf("output at the limit ends: %q", got[max(0, len(got)-80):])
	}
	args, _ = json.Marshal(map[string]any{"sql": sql + ` UNION ALL SELECT 'x'`, "limit": 200})
	if got := call(t, l, "query", string(args), false); !strings.HasSuffix(got, "(first 103 rows: output too large; select fewer columns or rows)\n") {
		t.Errorf("output past the limit ends: %q", got[max(0, len(got)-80):])
	}
}

func TestLibraryHelpers(t *testing.T) {
	t.Parallel()
	l := &Library{}
	for _, tc := range []struct {
		raw  string
		want int64
	}{{`5`, 5}, {`"5"`, 5}, {`1`, 1}, {`0`, 0}, {`"0"`, 0}, {`-1`, 0}, {`"abc"`, 0}} {
		id, err := l.idArg(json.RawMessage(tc.raw))
		if id != tc.want || (err != nil) != (tc.want == 0) {
			t.Errorf("idArg(%s) = %d, %v; want %d", tc.raw, id, err, tc.want)
		}
	}

	for n, want := range map[int]int{0: defaultListRows, 1: 1, 500: 500, -1: 0, 501: 0} {
		got, err := listLimit(n)
		if got != want || (err != nil) != (want == 0) {
			t.Errorf("listLimit(%d) = %d, %v; want %d", n, got, err, want)
		}
	}

	if s := mcp.Schema(nil); fmt.Sprint(s) != "map[additionalProperties:false properties:map[] type:object]" {
		t.Errorf("mcp.Schema(nil) = %v", s)
	}
	if s := mcp.Schema(map[string]any{"a": 1}, "a"); fmt.Sprint(s) != "map[additionalProperties:false properties:map[a:1] required:[a] type:object]" {
		t.Errorf("object with a required property = %v", s)
	}

	if got := cut("añb", 3); got != "añb" {
		t.Errorf("cut to its own length: %q", got)
	}
	if got := cut("añb", 2); got != "añ…[+1 chars]" {
		t.Errorf("cut one short: %q", got)
	}
}

func TestFindOnlyUser(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	if _, err := FindUser(t.Context(), d, ""); err == nil || !strings.Contains(err.Error(), "no users") {
		t.Errorf("no users: %v", err)
	}
	if _, err := d.Exec(`INSERT INTO users (id, display_name, auth_subject, locale) VALUES (7, 'Alex', 'alex@example.com', 'ca')`); err != nil {
		t.Fatal(err)
	}
	if u, err := FindUser(t.Context(), d, ""); err != nil || u != (User{ID: 7, DisplayName: "Alex", Lang: "ca"}) {
		t.Errorf("the only user: %+v %v", u, err)
	}
}

func TestRemoteServerAccess(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	l := library(t, d, "alex@example.com")

	read := l.NewRemoteServer("1", nil)
	if !strings.Contains(read.Instructions, ", read-only.") || strings.Contains(read.Instructions, "find_work") {
		t.Errorf("read-only instructions: %s", read.Instructions)
	}
	write := mcp.Tool{Name: "undo_action", InputSchema: mcp.Schema(nil)}
	rw := l.NewRemoteServer("1", []mcp.Tool{write})
	if !strings.Contains(rw.Instructions, "which this connection may also change.") || !strings.Contains(rw.Instructions, "undo_action takes it back") {
		t.Errorf("read-write instructions: %s", rw.Instructions)
	}
	names := make([]string, len(rw.Tools))
	for i, tool := range rw.Tools {
		names[i] = tool.Name
	}
	if want := append(slices.Clone(RemoteTools), "undo_action"); !slices.Equal(names, want) {
		t.Errorf("tools %v, want %v", names, want)
	}
}

// What breaks in the database goes to the log, not to the assistant,
// which gets what it can act on.
func TestRemoteServerBroken(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	fails := func(err func(context.Context) error) func(context.Context, json.RawMessage) (string, error) {
		return func(ctx context.Context, _ json.RawMessage) (string, error) { return "", err(ctx) }
	}
	broken := func(ctx context.Context) error {
		_, err := d.ExecContext(ctx, `DELETE FROM secrets`)
		return fmt.Errorf("deleting: %w", err)
	}
	srv := library(t, d, "alex@example.com").NewRemoteServer("1", []mcp.Tool{
		{Name: "broken", Call: fails(broken)},
		{Name: "refused", Call: fails(func(context.Context) error { return errors.New("say which") })},
		{Name: "fine", Call: func(context.Context, json.RawMessage) (string, error) { return "done", nil }},
	})
	var log bytes.Buffer
	srv.Log = slog.New(slog.NewTextHandler(&log, nil))
	call := func(ctx context.Context, name string) (string, error) {
		return srv.Tools[slices.IndexFunc(srv.Tools, func(t mcp.Tool) bool { return t.Name == name })].Call(ctx, nil)
	}
	if out, err := call(t.Context(), "fine"); out != "done" || err != nil {
		t.Errorf("fine: %q, %v", out, err)
	}
	if _, err := call(t.Context(), "refused"); err == nil || err.Error() != "say which" {
		t.Errorf("refused: %v", err)
	}
	if log.Len() > 0 {
		t.Errorf("logged %s", log.String())
	}
	if _, err := call(t.Context(), "broken"); err == nil || err.Error() != "something broke in Butaca; its log says what" {
		t.Errorf("broken: %v", err)
	}
	if got := log.String(); strings.Count(got, "\n") != 1 || !strings.Contains(got, "tool=broken") || !strings.Contains(got, "no such table: secrets") {
		t.Errorf("logged %q", got)
	}
}

// A call whose time is up isn't broken: the protocol says it gave up.
func TestRemoteServerOutOfTime(t *testing.T) {
	t.Parallel()
	_, d := seeded(t)
	srv := library(t, d, "alex@example.com").NewRemoteServer("1", nil)
	var log bytes.Buffer
	srv.Log = slog.New(slog.NewTextHandler(&log, nil))
	ctx, cancel := context.WithDeadline(t.Context(), time.Unix(0, 0))
	defer cancel()
	if _, err := srv.Tools[0].Call(ctx, json.RawMessage(`{}`)); !errors.Is(err, context.DeadlineExceeded) || log.Len() > 0 {
		t.Errorf("%v, logged %q", err, log.String())
	}
}
