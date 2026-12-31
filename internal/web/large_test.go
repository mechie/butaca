package web

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
)

// Large libraries: the demo's first user (alex) with years of logging
// added (growLibrary), for BenchmarkLargeLibrary's timings,
// TestPagesStayIndexed's query plans and TestConnectionPageStaysFast.

const (
	// benchBy is how many entries BenchmarkLargeLibrary adds: a library
	// a few times the size of a heavy user's.
	benchBy = 10_000
	// plansBy is how many the tests below add: enough that reading
	// them shows, few enough to seed in seconds.
	plansBy = 2_000
)

var (
	largeMu  sync.Mutex
	largeDBs = map[int]func() (string, error){}
)

// largeLibrary is a copy of the sweep fixture's database with n more
// entries for alex and the planner's statistics gathered, made once per
// run and size: each caller gets its own copy.
func largeLibrary(tb testing.TB, n int) string {
	tb.Helper()
	largeMu.Lock()
	seed, ok := largeDBs[n]
	if !ok {
		seed = sync.OnceValues(func() (string, error) { return newLargeLibrary(context.Background(), n) })
		largeDBs[n] = seed
	}
	largeMu.Unlock()
	golden, err := seed()
	if err != nil {
		tb.Fatal(err)
	}
	return copyDB(tb, golden)
}

// copyDB copies a closed database into the test's own directory.
func copyDB(tb testing.TB, path string) string {
	tb.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		tb.Fatal(err)
	}
	out := filepath.Join(tb.TempDir(), "butaca.db")
	if err := os.WriteFile(out, b, 0o600); err != nil {
		tb.Fatal(err)
	}
	return out
}

func newLargeLibrary(ctx context.Context, n int) (string, error) {
	f, err := sharedSweepFixture()
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(f.golden)
	if err != nil {
		return "", err
	}
	work := filepath.Join(sweepDir, fmt.Sprintf("large-%d-work.db", n))
	if err := os.WriteFile(work, b, 0o600); err != nil {
		return "", err
	}
	d, err := db.Open(ctx, work)
	if err != nil {
		return "", err
	}
	defer d.Close()
	if err := growLibrary(ctx, &store.Store{DB: d}, f.users[alex], n, testNow()); err != nil {
		return "", err
	}
	// What the app does at startup and daily, so the planner knows the
	// tables' sizes.
	if err := db.Optimize(ctx, d); err != nil {
		return "", err
	}
	golden := filepath.Join(sweepDir, fmt.Sprintf("large-%d.db", n))
	_, err = d.ExecContext(ctx, `VACUUM INTO ?`, golden)
	return golden, err
}

// growLibrary adds n entries to the user's library, shaped like a real
// one: every type, a third of the films and books from a provider,
// shows with seasons, passes spread over the 27 years to now (most done
// and scored, a few in progress, paused, given up or repeated), a fifth
// on the backlog with nothing logged, and tags, companions, activity,
// recommendations and board-game plays on a share of them.
func growLibrary(ctx context.Context, st *store.Store, userID int64, n int, now time.Time) error {
	types := []string{"movie", "book", "show", "game", "comic", "podcast", "board_game", "movie", "book", "show"}
	for i := range n {
		typ := types[i%len(types)]
		year := now.Year() - (i*7919)%27
		date := fuzzy.Date(fmt.Sprintf("%d-%02d", year, i%12+1))
		backlog := i%5 == 4
		title := fmt.Sprintf("Large %s %05d", typ, i)
		var id int64
		var err error
		if (typ == "movie" || typ == "book") && i%3 == 0 {
			src := map[string]string{"movie": "tmdb", "book": "hardcover"}[typ]
			var a store.Added
			a, err = st.AddFromCatalog(ctx, userID, store.CatalogWork{Type: typ, Title: title, ReleaseDate: fuzzy.Date(fmt.Sprint(year)),
				Source: src, ExternalIDs: map[string]any{src: 900_000 + i}}, backlog)
			id = a.EntryID
		} else {
			seasons := 0
			if typ == "show" {
				seasons = 1 + i%4
			}
			id, err = st.AddEntry(ctx, userID, store.NewEntry{Type: typ, Title: title, ReleaseDate: fuzzy.Date(fmt.Sprint(year)),
				Seasons: seasons, Backlog: backlog})
		}
		if err != nil {
			return fmt.Errorf("entry %d: %w", i, err)
		}
		if backlog {
			continue
		}
		seasons := []int64{0}
		if typ == "show" {
			if seasons, err = showSeasons(ctx, st.DB, id); err != nil {
				return err
			}
		}
		for k, season := range seasons {
			in := store.PassInput{SeasonID: season, Status: "done", Started: date, Finished: date, Score: (i+k)%10 + 1}
			switch {
			case i%97 == 0 && k == len(seasons)-1:
				in.Status, in.Finished, in.Score = "in_progress", "", 0
			case i%89 == 0 && k == len(seasons)-1:
				in.Status, in.Finished = "paused", ""
			case i%13 == 0:
				in.Status, in.Score = "dropped", 0
			case i%7 == 0:
				in.Score = 0
			}
			if i%4 == 0 {
				in.Companions = []string{fmt.Sprintf("Large Friend %d", i%60)}
			}
			if _, err := st.AddPass(ctx, userID, id, in); err != nil {
				return fmt.Errorf("pass %d: %w", i, err)
			}
		}
		if i%20 == 0 && typ != "show" {
			again := fuzzy.Date(fmt.Sprint(min(year+3, now.Year())))
			if _, err := st.AddPass(ctx, userID, id, store.PassInput{Status: "done", Started: again, Finished: again, Score: i%10 + 1}); err != nil {
				return err
			}
		}
		if i%2 == 0 {
			if err := st.AddTag(ctx, userID, id, fmt.Sprintf("large%d", i%40)); err != nil {
				return err
			}
		}
		// The year before the pass's: activity can't log a year a pass
		// already counts.
		if i%5 == 0 {
			if err := st.AddActivity(ctx, userID, id, fuzzy.Date(fmt.Sprint(year-1)), "", false); err != nil {
				return err
			}
		}
		if i%6 == 0 {
			if err := st.AddRecommendation(ctx, userID, id, fmt.Sprintf("Large Friend %d", i%60), "", "", date); err != nil {
				return err
			}
		}
		// Board games get a few plays each, with players, so that a scan
		// of every user's plays or players reads more than scanBudget.
		if typ == "board_game" {
			for k := range 2 + i%5 {
				var others []string
				for m := range 1 + (i+k)%3 {
					others = append(others, fmt.Sprintf("Large Friend %d", (i+k+m)%60))
				}
				played := fuzzy.Date(fmt.Sprintf("%d-%02d-%02d", year, i%12+1, k+1))
				if _, err := st.AddPlay(ctx, userID, id, store.PlayInput{Date: played, Outcome: "competitive", Played: true, IWon: (i+k)%2 == 0,
					Others: others}); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// showSeasons lists a show entry's seasons in order.
func showSeasons(ctx context.Context, d *sql.DB, entryID int64) ([]int64, error) {
	rows, err := d.QueryContext(ctx, `SELECT w.id FROM works w JOIN library_entries e ON e.work_id = w.parent_id
		WHERE e.id = ? ORDER BY w.sort_index`, entryID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var s int64
		if err := rows.Scan(&s); err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// run is one statement's execution and what it cost SQLite.
type run struct {
	sql, expanded string
	took          time.Duration
	// scanned is the rows it stepped through in full scans and in
	// indexes it built on the spot: rows no index narrowed.
	scanned int
	steps   int // virtual machine instructions
}

// runLog records every statement run on a database's connections.
type runLog struct {
	mu   sync.Mutex
	runs []run
}

func (l *runLog) take() []run {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.runs
	l.runs = nil
	return out
}

// openLogged opens a database with the app's connection settings and
// logs every statement run on it.
func openLogged(tb testing.TB, path string) (*sql.DB, *runLog) {
	tb.Helper()
	l := &runLog{}
	d, err := driver.Open("file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate",
		func(c *sqlite3.Conn) error {
			return errors.Join(db.Functions(c), c.Trace(sqlite3.TRACE_PROFILE, func(_ sqlite3.TraceEvent, a1, a2 any) error {
				s, ok := a1.(*sqlite3.Stmt)
				if !ok {
					return nil
				}
				ns, _ := a2.(int64)
				r := run{sql: s.SQL(), expanded: s.ExpandedSQL(), took: time.Duration(ns),
					scanned: s.Status(sqlite3.STMTSTATUS_FULLSCAN_STEP, true) + s.Status(sqlite3.STMTSTATUS_AUTOINDEX, true),
					steps:   s.Status(sqlite3.STMTSTATUS_VM_STEP, true)}
				l.mu.Lock()
				l.runs = append(l.runs, r)
				l.mu.Unlock()
				return nil
			}))
		})
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() { d.Close() })
	return d, l
}

// getPage is a GET route called as the sweep calls it.
type getPage struct{ name, path string }

// getPages lists every GET route the sweep knows that answers 200, with
// the user's own IDs, but the images (files, not queries).
func getPages(tb testing.TB, f *sweepFixture, d *sql.DB, login string) []getPage {
	tb.Helper()
	var out []getPage
	for _, r := range sweepRoutes {
		if !strings.HasPrefix(r.pattern, "GET ") || r.want != 0 || r.pattern == "GET /covers/{name}" || r.pattern == "GET /photos/{name}" {
			continue
		}
		_, p, q := fill(tb, r.pattern, r.form, f.values(tb, d, r, login))
		if q != "" {
			p += "?" + q
		}
		out = append(out, getPage{r.pattern, p})
	}
	return out
}

func get(tb testing.TB, h http.Handler, login, path string) {
	tb.Helper()
	r := httptest.NewRequest(http.MethodGet, "https://butaca.example.ts.net"+path, nil)
	r.Header.Set(loginHeader, login)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != http.StatusOK {
		tb.Fatalf("GET %s: %d", path, w.Code)
	}
}

// BenchmarkLargeLibrary times every page on a library of benchBy more
// entries, as its owner. Besides time it reports what a page asks of SQLite, which
// doesn't vary between machines: statements run, rows read without an
// index (scanned/op) and virtual machine steps (steps/op). With -v it
// names each page's statements that took over a tenth of its time.
// Seeding the library takes about half a minute.
//
//	go test ./internal/web -run '^$' -bench LargeLibrary -benchtime 10x
//	go test ./internal/web -run '^$' -bench 'LargeLibrary/library$' -v
func BenchmarkLargeLibrary(b *testing.B) {
	f, err := sharedSweepFixture()
	if err != nil {
		b.Fatal(err)
	}
	d, log := openLogged(b, largeLibrary(b, benchBy))
	h := New(fullConfig(b, d, f.ids, f.coversDir))
	for _, p := range getPages(b, f, d, alex) {
		b.Run(strings.TrimPrefix(p.name, "GET /"), func(b *testing.B) {
			get(b, h, alex, p.path) // warm the caches
			log.take()
			var stmts, scanned, steps int
			took := map[string]time.Duration{}
			for b.Loop() {
				get(b, h, alex, p.path)
				for _, r := range log.take() {
					stmts++
					scanned += r.scanned
					steps += r.steps
					took[r.sql] += r.took
				}
			}
			n := float64(b.N)
			b.ReportMetric(float64(stmts)/n, "stmts/op")
			b.ReportMetric(float64(scanned)/n, "scanned/op")
			b.ReportMetric(float64(steps)/n, "steps/op")
			if testing.Verbose() {
				for _, q := range slices.SortedFunc(maps.Keys(took), func(a, c string) int { return int(took[c] - took[a]) }) {
					if took[q] > b.Elapsed()/10 {
						b.Logf("%3d%% %s", 100*took[q]/b.Elapsed(), short(q, 160))
					}
				}
			}
		})
	}
}

// short is a statement on one line, cut to n bytes.
func short(sql string, n int) string {
	s := strings.Join(strings.Fields(sql), " ")
	if len(s) > n {
		s = s[:n] + "…"
	}
	return s
}

// scanBudget is how many more rows, read without an index, a page's
// statement may take on TestPagesStayIndexed's large database than on
// the demo's. Scanning another user's plansBy entries takes several
// times as many.
const scanBudget = 500

// knownScans are statements that read other users' rows, which
// TestPagesStayIndexed allows: a part of the statement's text, and why.
var knownScans = []struct{ sql, why string }{
	{"v_year_score", "the view groups, and SQLite takes a filter on a grouped subquery no further than its HAVING, so it's worked out for every user; the year's rankings and best are built on it"},
}

// TestPagesStayIndexed runs every page as robin, whose library is the
// demo's, on the demo database and again after alex has plansBy more
// entries, and fails on any statement whose cost grew: one that reads
// other users' rows, through a full scan, an index built on the spot or
// a range of rows no index narrowed to robin's. The page would then slow
// down with everyone's library on the server, its owner's included. It
// counts what SQLite did, not time, so it doesn't flake; a failure shows
// the statement and its plan (EXPLAIN QUERY PLAN).
func TestPagesStayIndexed(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds a large library")
	}
	f := loadSweepFixture(t)
	type cost struct{ scanned, steps int }
	measure := func(path string) (*sql.DB, map[string]map[string]cost, map[string]string) {
		d, log := openLogged(t, path)
		if err := db.Optimize(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		h := New(fullConfig(t, d, f.ids, f.coversDir))
		costs := map[string]map[string]cost{}
		expanded := map[string]string{}
		for _, p := range getPages(t, f, d, sweepAttacker) {
			get(t, h, sweepAttacker, p.path) // warm the caches
			log.take()
			get(t, h, sweepAttacker, p.path)
			c := map[string]cost{}
			for _, r := range log.take() {
				c[r.sql] = cost{c[r.sql].scanned + r.scanned, c[r.sql].steps + r.steps}
				expanded[r.sql] = r.expanded
			}
			costs[p.name] = c
		}
		return d, costs, expanded
	}
	_, small, _ := measure(copyDB(t, f.golden))
	d, large, expanded := measure(largeLibrary(t, plansBy))

	used := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(large)) {
		for q, c := range large[name] {
			before := small[name][q]
			// A range no index narrows reads rows without counting them
			// as scanned; its steps grow with them.
			if c.scanned-before.scanned <= scanBudget && c.steps-before.steps <= 10*scanBudget {
				continue
			}
			if i := slices.IndexFunc(knownScans, func(k struct{ sql, why string }) bool { return strings.Contains(q, k.sql) }); i >= 0 {
				used[knownScans[i].sql] = true
				continue
			}
			t.Errorf("%s: a statement reads another user's rows: %d rows without an index (%d on the demo library), %d steps (%d):\n%s\nplan:\n%s",
				name, c.scanned, before.scanned, c.steps, before.steps, short(q, 600), plan(t, d, expanded[q]))
		}
	}
	for _, k := range knownScans {
		if !used[k.sql] {
			t.Errorf("knownScans: no page scans with %q any more; remove it", k.sql)
		}
	}
}

// TestConnectionPageStaysFast opens an assistant's connection as alex, on
// the demo database and again after plansBy more entries logged since its
// actions, and fails when what it reads of the change log grew: what each
// action can still undo depends on its own rows, not on all that changed
// since.
func TestConnectionPageStaysFast(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds a large library")
	}
	f := loadSweepFixture(t)
	const page = "GET /settings/connections/{id}"
	measure := func(path string) (steps, stmts int) {
		d, log := openLogged(t, path)
		if err := db.Optimize(t.Context(), d); err != nil {
			t.Fatal(err)
		}
		pages := getPages(t, f, d, alex)
		i := slices.IndexFunc(pages, func(p getPage) bool { return p.name == page })
		if i < 0 {
			t.Fatalf("%s isn't among the pages", page)
		}
		h := New(fullConfig(t, d, f.ids, f.coversDir))
		log.take()
		get(t, h, alex, pages[i].path)
		for _, r := range log.take() {
			if strings.Contains(r.sql, "change_log") {
				steps, stmts = steps+r.steps, stmts+1
			}
		}
		return steps, stmts
	}
	small, stmts := measure(copyDB(t, f.golden))
	if stmts == 0 {
		t.Fatal("the page reads nothing of the change log: the demo's connection has no actions?")
	}
	if large, _ := measure(largeLibrary(t, plansBy)); large-small > 10*scanBudget {
		t.Errorf("reading the change log took %d steps, %d on the demo library", large, small)
	}
}

// plan is the part of a statement's query plan (EXPLAIN QUERY PLAN)
// that reads a table whole or builds an index for one statement, with
// the steps that lead to it.
func plan(t *testing.T, d *sql.DB, query string) string {
	t.Helper()
	rows, err := d.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+query)
	if err != nil {
		return err.Error()
	}
	defer rows.Close()
	type step struct {
		id, parent, depth int
		detail            string
		shown             bool
	}
	steps := map[int]*step{0: {}}
	var order []*step
	built := map[string]bool{} // subqueries' results, which are scanned whole
	for rows.Next() {
		s := &step{}
		var unused int
		if err := rows.Scan(&s.id, &s.parent, &unused, &s.detail); err != nil {
			return err.Error()
		}
		s.depth = steps[s.parent].depth + 1
		steps[s.id] = s
		order = append(order, s)
		if m := subquery.FindStringSubmatch(s.detail); m != nil {
			built[m[1]] = true
		}
	}
	if err := rows.Err(); err != nil {
		return err.Error()
	}
	for _, s := range order {
		m := scan.FindStringSubmatch(s.detail)
		if m == nil || m[1] != "" && built[m[1]] {
			continue
		}
		for ; s != nil && !s.shown; s = steps[s.parent] {
			s.shown = true
		}
	}
	var b strings.Builder
	for _, s := range order {
		if s.shown {
			fmt.Fprintf(&b, "%s%s\n", strings.Repeat("  ", s.depth), s.detail)
		}
	}
	return b.String()
}

var (
	// scan matches a step that reads a table whole (naming it) or builds
	// an index, or walks a range of rowids.
	scan     = regexp.MustCompile(`^SCAN ([a-z_]+)(?: |$)|AUTOMATIC|\(rowid>`)
	subquery = regexp.MustCompile(`^(?:CO-ROUTINE|MATERIALIZE) ([a-z_]+)`)
)
