package web

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	sqlite "github.com/ncruces/go-sqlite3/driver"
)

// TestWriteFaults sends every form of the sweep once for each write it
// makes, that write failing as on a full disk: the answer must be an
// error, with nothing saved, so that nobody is told a save worked when it
// didn't, nor left with half of one. What a form saves in more than one
// step goes in one transaction (store.Shared.Together, which the jobs
// queued in it join). A cover isn't part of what's saved: one that can't
// be had is only logged (writes.write). A form that failed isn't taken for
// one sent already (once): sent again, it saves.
func TestWriteFaults(t *testing.T) {
	t.Parallel()
	f := loadSweepFixture(t)
	for _, r := range sweepRoutes {
		if !strings.HasPrefix(r.pattern, "POST ") {
			continue
		}
		name := r.pattern
		if r.again != "" {
			name += " again: " + r.again
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := f.failEachWrite(t, r, nil)
			_, listed := savesNothing[r.pattern]
			if saves := w.saved(); saves == listed {
				t.Errorf("saves something: %t, but in savesNothing: %t", saves, listed)
			}
		})
	}

	// Forms that save something only as sent here.
	show := withEpisodes{&fakeSource{works: map[string]provider.Work{}}}
	d := f.app(t).d
	var id string
	const tmdbShow = ` FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.type = 'show' AND w.external_ids ->> '$.tmdb' IS NOT NULL ORDER BY e.id LIMIT 1`
	if err := d.QueryRowContext(t.Context(), `SELECT CAST(w.external_ids ->> '$.tmdb' AS TEXT)`+tmdbShow, f.users[sweepAttacker]).Scan(&id); err != nil {
		t.Fatal(err)
	}
	tmdbID, err := strconv.Atoi(id)
	if err != nil {
		t.Fatal(err)
	}
	show.works[id] = provider.Work{Candidate: provider.Candidate{Source: "tmdb", ID: id, Type: "show", Title: "Renamed"},
		ExternalIDs: map[string]any{"tmdb": tmdbID}, Raw: []byte(`{}`)}
	games := &igdbSource{fakeSource{works: map[string]provider.Work{"9910010": {
		Candidate:   provider.Candidate{Source: "igdb", ID: "9910010", Type: "game", Title: "Ridge Runner"},
		ExternalIDs: map[string]any{"igdb": 9910010}, Raw: []byte(`{}`)}}}}
	// IGDB answers with a game that's in the library already.
	var known int
	if err := d.QueryRowContext(t.Context(), `SELECT w.external_ids ->> '$.igdb' FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ? AND e.deleted_at IS NULL AND NOT e.in_backlog AND w.external_ids ->> '$.igdb' IS NOT NULL ORDER BY e.id LIMIT 1`,
		f.users[sweepAttacker]).Scan(&known); err != nil {
		t.Fatal(err)
	}
	kept := &igdbSource{fakeSource{works: map[string]provider.Work{"9910010": {
		Candidate:   provider.Candidate{Source: "igdb", ID: strconv.Itoa(known), Type: "game", Title: "Ridge Runner"},
		ExternalIDs: map[string]any{"igdb": known}, Raw: []byte(`{}`)}}}}
	const igdbGame = `SELECT app_id AS app FROM steam_games WHERE user_id = ?1 AND igdb_id = 9910010`
	st, robin := &store.Store{DB: d}, f.users[sweepAttacker]
	var game int64
	if err := d.QueryRowContext(t.Context(), brokenPlay, robin).Scan(&game); err != nil {
		t.Fatal(err)
	}
	split, err := st.SteamSplit(t.Context(), robin, game)
	if err != nil {
		t.Fatal(err)
	}
	found, err := st.SteamHealth(t.Context(), robin, false, func(string) store.Window { return store.Window{} })
	if err != nil || len(found.Games[store.HealthSteamDates]) == 0 {
		t.Fatalf("no game lacks Steam's dates: %v", err)
	}
	undated := found.Games[store.HealthSteamDates][0]
	for _, c := range []struct {
		name string
		src  provider.Source
		r    sweepRoute
		job  string // one the form queues with what it saves; "": none
	}{
		{"a playthrough split", nil, sweepRoute{pattern: "POST /entries/{id}/split", ids: brokenPlay,
			form: url.Values{"shown": {split.Shown()}}.Encode()}, ""},
		{"a playthrough's dates", nil, sweepRoute{pattern: "POST /entries/" + f.ids.Encode(undated.Entry.ID) + "/steam-dates",
			form: url.Values{"started": {string(undated.Dates.Started)}, "finished": {string(undated.Dates.Finished)}}.Encode()}, ""},
		{"a game IGDB knows", games, sweepRoute{pattern: "POST /inbox/steam/{app}/track", ids: igdbGame, form: "then=backlog"}, steamsync.KindAchievements},
		{"a game in the library", kept, sweepRoute{pattern: "POST /inbox/steam/{app}/track", ids: igdbGame, form: "then=backlog"}, ""},
		{"a TMDB show's episodes", show, sweepRoute{pattern: "POST /entries/{id}/refresh", ids: `SELECT e.id` + tmdbShow}, refresh.KindEpisodes},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			w := f.failEachWrite(t, c.r, c.src)
			if c.job != "" && !slices.Contains(w.jobs, c.job) || !w.saved() {
				t.Errorf("no %q job queued, only %v, or nothing saved:\n%s", c.job, w.jobs, w)
			}
		})
	}
}

// TestImportFaults is TestWriteFaults for an import, which needs a file and
// an empty library.
func TestImportFaults(t *testing.T) {
	t.Parallel()
	src := dbtest.Migrated(t)
	from := newApp(t, src)
	from.post("/add", form("type", "book", "title", "The Long Orbit", "then", "backlog", "genre", "drama"))
	if _, err := src.ExecContext(t.Context(), `INSERT INTO matches (user_id, work_id) SELECT user_id, work_id FROM library_entries;
		UPDATE users SET theme = 'dark'`); err != nil {
		t.Fatal(err)
	}
	doc := from.get("/export/json")

	d := dbtest.Migrated(t)
	f := &sweepFixture{golden: filepath.Join(t.TempDir(), "empty.db"), coversDir: t.TempDir(), ids: testIDs(t, d)}
	(&sweepApp{d: d, h: New(fullConfig(t, d, f.ids, f.coversDir))}).do(http.MethodGet, importPath, "") // makes the user
	if _, err := d.ExecContext(t.Context(), `VACUUM INTO ?`, f.golden); err != nil {
		t.Fatal(err)
	}
	w := f.failWrites(t, sweepRoute{pattern: "POST " + importPath}, importPath,
		"--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"export.json\"\r\n\r\n"+doc+"\r\n--x--\r\n", nil)
	if !slices.Contains(w.jobs, match.Kind) || !strings.Contains(w.String(), "UPDATE users") {
		t.Errorf("no match queued, or no setting imported:\n%s", w)
	}
}

// A game tapped twice at once in the inbox is added once, though both taps
// found it untracked: the second is answered between the first's look and
// its save.
func TestGameTappedTwiceAtOnce(t *testing.T) {
	t.Parallel()
	f := loadSweepFixture(t)
	for _, r := range sweepRoutes {
		if !strings.HasPrefix(r.pattern, "POST /inbox/games/") && !strings.HasPrefix(r.pattern, "POST /inbox/steam/") &&
			!strings.HasPrefix(r.pattern, "POST /inbox/wishlist/") || !strings.HasSuffix(r.pattern, "/track") {
			continue
		}
		for _, then := range []string{"start", "backlog"} {
			t.Run(r.pattern+" "+then, func(t *testing.T) {
				t.Parallel()
				d, w, changes := f.faulty(t, 0)
				defer d.Close()
				defer changes.Close()
				a := &sweepApp{d: d, h: New(fullConfig(t, d, f.ids, f.coversDir))}
				count := func() (entries, backlog int) {
					if err := d.QueryRowContext(t.Context(), `SELECT count(*), sum(in_backlog) FROM library_entries WHERE user_id = ? AND deleted_at IS NULL`,
						f.users[sweepAttacker]).Scan(&entries, &backlog); err != nil {
						t.Fatal(err)
					}
					return entries, backlog
				}
				method, path, body := fill(t, r.pattern, r.form, f.values(t, d, r, sweepAttacker))
				body = regexp.MustCompile(`then=\w+`).ReplaceAllString(body, "then="+then)
				entries, backlog := count()
				var second *httptest.ResponseRecorder
				w.begun, w.begin = 0, func(n int) {
					if n == 2 { // after the one that reads who's signed in
						second = a.do(method, path, body)
					}
				}
				first := a.do(method, path, body)
				if second == nil {
					t.Fatal("the first tap was saved without a transaction")
				}
				if first.Code != http.StatusSeeOther || second.Code != http.StatusSeeOther || first.Header().Get("Location") != second.Header().Get("Location") {
					t.Errorf("answered %d %s, and %d %s", first.Code, first.Header().Get("Location"), second.Code, second.Header().Get("Location"))
				}
				want := 0
				if then == "backlog" {
					want = 1
				}
				if e, b := count(); e != entries+1 || b != backlog+want {
					t.Errorf("%d entries added, %d to the backlog; want 1, %d", e-entries, b-backlog, want)
				}
			})
		}
	}
}

// savesNothing are the routes whose form in sweepRoutes saves nothing, and
// where failing what they save is tested.
var savesNothing = map[string]string{
	"POST /import":                   "takes a file: TestImportFaults",
	"POST /oauth/authorize":          "answers a client's request: kit/oauth",
	"POST /entries/{id}/refresh":     "its provider has nothing of the film: below",
	"POST /entries/{id}/split":       "what it shows is worked out: below",
	"POST /entries/{id}/steam-dates": "what it shows is worked out: below",
}

// igdbSource is a fake IGDB.
type igdbSource struct{ fakeSource }

func (*igdbSource) ID() string      { return "igdb" }
func (*igdbSource) Types() []string { return []string{"game"} }

// failEachWrite sends a route's form once whole and once for each write
// that made, that one failing. src, if set, is the app's only provider. It
// returns the whole one's writes.
func (f *sweepFixture) failEachWrite(t *testing.T, r sweepRoute, src provider.Source) *writes {
	t.Helper()
	_, path, body := fill(t, r.pattern, r.form, f.values(t, f.app(t).d, r, sweepAttacker))
	return f.failWrites(t, r, path, strings.TrimPrefix(body+"&once=K", "&"), src)
}

// failWrites is failEachWrite with r's path and form filled in.
func (f *sweepFixture) failWrites(t *testing.T, r sweepRoute, path, body string, src provider.Source) *writes {
	t.Helper()
	// send answers the form with its nth write failing (0: none), and says
	// whether anything was committed: what's saved can look like what was
	// there. Then it's sent again, with nothing failing.
	type answer struct {
		code  int
		to    string
		saved bool
	}
	send := func(n int) (first, again answer, w *writes) {
		d, w, changes := f.faulty(t, n)
		defer d.Close()
		defer changes.Close()
		cfg := fullConfig(t, d, f.ids, f.coversDir)
		if src != nil {
			cfg.Sources = []provider.Source{src}
			cfg.Refresh.Sources, cfg.Matcher.Sources = cfg.Sources, cfg.Sources
			cfg.Covers = nil // the game has one at IGDB, and tests ask no site
		}
		a := &sweepApp{d: d, h: New(cfg)}
		version := func() db.Version {
			v, err := changes.Version(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
		do := func() answer {
			before := version()
			res := a.do(http.MethodPost, path, body)
			return answer{res.Code, res.Header().Get("Location"), version() != before}
		}
		w.start()
		first = do()
		w.stop()
		return first, do(), w
	}
	usual, _, all := send(0)
	if usual.code >= http.StatusBadRequest && usual.code != r.want {
		t.Fatalf("%s %.500s: %d", path, body, usual.code)
	}
	for n := 1; n <= len(all.made); n++ {
		failed, again, w := send(n)
		if len(w.made) < n {
			t.Errorf("write %d of %d wasn't made this time", n, len(all.made))
			continue
		}
		if failed.code < http.StatusInternalServerError || failed.saved {
			t.Errorf("write %d of %d failed: answered %d (usually %d), saved some: %t\n%s", n, len(all.made), failed.code, usual.code, failed.saved, w)
		}
		if again != usual {
			t.Errorf("write %d of %d failed, and sent again: %+v, want %+v", n, len(all.made), again, usual)
		}
	}
	return all
}

// writes counts what is written through a database, commits included, and
// fails the nth.
type writes struct {
	mu   sync.Mutex
	on   bool
	fail int
	made []string
	jobs []string // the kinds of those queued
	// begin, if set, is called before each transaction with how many that
	// makes.
	begin func(n int)
	begun int
}

var errFullDisk = errors.New("database or disk is full")

func (w *writes) start() { w.mu.Lock(); w.on = true; w.mu.Unlock() }
func (w *writes) stop()  { w.mu.Lock(); w.on = false; w.mu.Unlock() }

func (w *writes) write(query string, args []driver.NamedValue) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.on {
		return nil
	}
	if strings.HasPrefix(query, "INSERT INTO jobs") {
		kind, _ := args[0].Value.(string)
		if kind == refresh.KindCover {
			return nil
		}
		w.jobs = append(w.jobs, kind)
	}
	w.made = append(w.made, query)
	if len(w.made) == w.fail {
		return errFullDisk
	}
	return nil
}

// saved reports whether anything was written, not only committed.
func (w *writes) saved() bool {
	return slices.ContainsFunc(w.made, func(q string) bool { return q != "COMMIT" })
}

// String lists the writes, one to a line.
func (w *writes) String() string {
	var b strings.Builder
	for i, q := range w.made {
		mark := " "
		if i+1 == w.fail {
			mark = ">"
		}
		q = strings.Join(strings.Fields(q), " ")
		fmt.Fprintf(&b, "%s %.110s\n", mark, q)
	}
	return b.String()
}

// faulty opens a copy of the fixture's database whose nth write fails,
// and watches it for commits.
func (f *sweepFixture) faulty(t *testing.T, n int) (*sql.DB, *writes, *db.Changes) {
	t.Helper()
	b, err := os.ReadFile(f.golden)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "butaca.db")
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// As db.Open sets a connection up.
	dsn := url.URL{Scheme: "file", OmitHost: true, Path: path,
		RawQuery: "_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)&_txlock=immediate"}
	c, err := (&sqlite.SQLite{}).OpenConnector(dsn.String())
	if err != nil {
		t.Fatal(err)
	}
	w := &writes{fail: n}
	d := sql.OpenDB(faultyConnector{c, w})
	if err := d.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	changes, err := db.WatchChanges(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	return d, w, changes
}

// The driver's connector, connections, transactions and statements, with
// their writes going through writes.
type (
	faultyConnector struct {
		driver.Connector
		w *writes
	}
	faultyConn struct {
		driver.Conn
		w *writes
	}
	faultyTx struct {
		driver.Tx
		w *writes
	}
	faultyStmt struct {
		driver.Stmt
		query string
		w     *writes
	}
)

func (c faultyConnector) Connect(ctx context.Context) (driver.Conn, error) {
	conn, err := c.Connector.Connect(ctx)
	if err != nil {
		return nil, err
	}
	if err := db.Functions(conn.(sqlite.Conn).Raw()); err != nil {
		return nil, errors.Join(err, conn.Close())
	}
	return &faultyConn{conn, c.w}, nil
}

func (c *faultyConn) IsValid() bool { return c.Conn.(driver.Validator).IsValid() }

func (c *faultyConn) ResetSession(ctx context.Context) error {
	return c.Conn.(driver.SessionResetter).ResetSession(ctx)
}

func (c *faultyConn) CheckNamedValue(v *driver.NamedValue) error {
	return c.Conn.(driver.NamedValueChecker).CheckNamedValue(v)
}

func (c *faultyConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	c.w.mu.Lock()
	c.w.begun++
	begin, n := c.w.begin, c.w.begun
	c.w.mu.Unlock()
	if begin != nil {
		begin(n)
	}
	tx, err := c.Conn.(driver.ConnBeginTx).BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &faultyTx{tx, c.w}, nil
}

func (c *faultyConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	s, err := c.Conn.(driver.ConnPrepareContext).PrepareContext(ctx, query)
	if err != nil {
		return nil, err
	}
	return &faultyStmt{s, query, c.w}, nil
}

func (t *faultyTx) Commit() error {
	if err := t.w.write("COMMIT", nil); err != nil {
		return errors.Join(err, t.Tx.Rollback())
	}
	return t.Tx.Commit()
}

func (s *faultyStmt) CheckNamedValue(v *driver.NamedValue) error {
	return s.Stmt.(driver.NamedValueChecker).CheckNamedValue(v)
}

func (s *faultyStmt) ExecContext(ctx context.Context, args []driver.NamedValue) (driver.Result, error) {
	if err := s.w.write(s.query, args); err != nil {
		return nil, err
	}
	return s.Stmt.(driver.StmtExecContext).ExecContext(ctx, args)
}

// returning matches a write that is read from (RETURNING).
var returning = regexp.MustCompile(`(?i)\breturning\b`)

func (s *faultyStmt) QueryContext(ctx context.Context, args []driver.NamedValue) (driver.Rows, error) {
	if returning.MatchString(s.query) {
		if err := s.w.write(s.query, args); err != nil {
			return nil, err
		}
	}
	return s.Stmt.(driver.StmtQueryContext).QueryContext(ctx, args)
}
