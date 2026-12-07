package web

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/oauth"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
)

// The sweep (TestRouteSweep) checks three rules on every route the app
// registers, so a new route can't forget them:
//
//   - Scoping: a route reached with another user's row ID, in its path
//     or its form, does what it does with an ID that names no row. Path
//     IDs get a 404.
//   - GETs change nothing, so cross-origin protection (which only guards
//     the other methods) is enough.
//   - No row ID leaves as an integer (internal/pid).
//
// Two users get the demo library (internal/demo), so each has a row of
// every kind; then every table's IDs are moved to their own range of
// ten-digit numbers, which no other number in a page looks like. Each
// request runs as robin on a fresh copy of that database: first with
// robin's own IDs (it must succeed, which shows the form is valid), then
// with one ID swapped for alex's, then for an ID that names no row. The
// last two must answer alike and change the database alike.

const (
	sweepVictim   = alex
	sweepAttacker = "robin@example.com"
	idBase        = 8_000_000_000 // where the moved IDs start
	idStride      = 10_000_000    // each table's range
)

// sweepRoute is one registered route and how to call it.
type sweepRoute struct {
	pattern string
	// ids selects one row of the user's IDs (?1 is the user ID): a column
	// per path wildcard and per {placeholder} in form. Columns in rawCols
	// are used as they are; the rest are row IDs, encoded and swapped.
	ids string
	// form is the POST body, or the GET query, with {column} placeholders.
	form string
	// want is the status of robin's own request; 0 means 200 for GET, 303
	// for POST.
	want int
	// leaks says why this route may show row IDs as integers.
	leaks string
	// missing is, for a column that isn't a row ID, a value naming
	// nothing; with it the column is swapped like a row ID.
	missing map[string]string
}

// rawCols are wildcards and fields that aren't row IDs.
var rawCols = map[string]bool{"year": true, "type": true, "format": true, "app": true, "name": true, "seed": true, "anilist1": true, "anilist2": true}

var wildcardRE = regexp.MustCompile(`\{([a-z0-9]+)\}`)

// sweepFixture is the seeded database the sweep copies for each request.
type sweepFixture struct {
	golden    string // path of the seeded database, closed
	coversDir string
	ids       *pid.Codec
	users     map[string]int64 // login → user ID
	digest    map[string]string
	moved     map[int64]bool // every row ID in the database
}

// sweepSeries gives a user a shared series of their own: a book they
// finished, and the next one out since.
func sweepSeries(ctx context.Context, st *store.Store, userID int64, n int) error {
	book, series := strconv.Itoa(979100+n), strconv.Itoa(979200+n)
	a, err := st.AddFromCatalog(ctx, userID, store.CatalogWork{Type: "book", Title: "Sweep Saga " + strconv.Itoa(n), Source: "hardcover",
		ExternalIDs: map[string]any{"hardcover": 979100 + n, "hardcover_series": 979200 + n}}, false)
	if err != nil {
		return err
	}
	if _, err := st.AddPass(ctx, userID, a.EntryID, store.PassInput{Status: "done", Finished: "2025-01"}); err != nil {
		return err
	}
	m := func(id, num, rel string) provider.SeriesMember {
		return provider.SeriesMember{Number: num, Candidate: provider.Candidate{Source: "hardcover", ID: id, Type: "book",
			Title: "Sweep Saga " + num, ReleaseDate: fuzzy.Date(rel)}}
	}
	_, err = (&store.Shared{DB: st.DB}).ApplySeries(ctx, "hardcover", series, &provider.Series{Name: "Sweep Saga " + strconv.Itoa(n),
		Members: []provider.SeriesMember{m(book, "1", "2024-01-01"), m(strconv.Itoa(979300+n), "2", "2026-06-01")}})
	return err
}

func loadSweepFixture(t *testing.T) *sweepFixture {
	t.Helper()
	f, err := newSweepFixture(t.Context(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func newSweepFixture(ctx context.Context, dir string) (*sweepFixture, error) {
	f := &sweepFixture{golden: filepath.Join(dir, "golden.db"), coversDir: filepath.Join(dir, "covers"), users: map[string]int64{}}
	if err := os.Mkdir(f.coversDir, 0o700); err != nil {
		return nil, err
	}
	seeded := filepath.Join(dir, "seeded.db")
	d, err := db.Open(ctx, seeded)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	if _, err := db.Migrate(ctx, d, db.Migrations); err != nil {
		return nil, err
	}
	st := &store.Store{DB: d}
	for i, login := range []string{sweepVictim, sweepAttacker} {
		u, err := (&store.Shared{DB: st.DB}).EnsureUser(ctx, login, "")
		if err != nil {
			return nil, err
		}
		// Without the demo's covers, which take most of a seed's time;
		// one cover on a custom work each is enough.
		if err := demo.Seed(ctx, st, u.ID, testNow(), ""); err != nil {
			return nil, fmt.Errorf("seeding %s: %w", login, err)
		}
		if err := sweepCover(ctx, d, f.coversDir, u.ID); err != nil {
			return nil, err
		}
		// The demo's series are shared by both; one only this user reads.
		if err := sweepSeries(ctx, st, u.ID, i); err != nil {
			return nil, err
		}
		// A remote MCP connection, for Settings.
		if _, err := d.ExecContext(ctx, `INSERT OR IGNORE INTO oauth_clients (id, name, redirect_uris, created_at)
			VALUES ('c1', 'Claude', '["https://claude.ai/api/mcp/auth_callback"]', '2026-10-24T11:00:00Z')`); err != nil {
			return nil, err
		}
		if _, err := d.ExecContext(ctx, `INSERT INTO oauth_grants (user_id, client_id, scope, resource, created_at, expires_at, used_at)
			VALUES (?, 'c1', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-24T11:00:00Z', '2027-01-22T11:00:00Z', '2026-10-24T11:00:00Z')`, u.ID); err != nil {
			return nil, err
		}
	}
	if err := moveIDs(ctx, d); err != nil {
		return nil, fmt.Errorf("moving IDs: %w", err)
	}
	if _, err := d.ExecContext(ctx, `VACUUM INTO ?`, f.golden); err != nil {
		return nil, err
	}

	g, err := db.Open(ctx, f.golden)
	if err != nil {
		return nil, err
	}
	defer g.Close()
	if f.ids, err = pid.Load(ctx, g); err != nil {
		return nil, err
	}
	for _, login := range []string{sweepVictim, sweepAttacker} {
		var id int64
		if err := g.QueryRowContext(ctx, `SELECT id FROM users WHERE auth_subject = ?`, login).Scan(&id); err != nil {
			return nil, err
		}
		f.users[login] = id
	}
	if f.digest, err = digest(ctx, g); err != nil {
		return nil, err
	}
	f.moved, err = rowIDs(ctx, g)
	return f, err
}

// sweepCover gives the user's first custom work a small cover of its
// own.
func sweepCover(ctx context.Context, d *sql.DB, dir string, userID int64) error {
	img := image.NewRGBA(image.Rect(0, 0, 40, 60))
	draw.Draw(img, img.Bounds(), &image.Uniform{color.RGBA{uint8(userID), 40, 80, 255}}, image.Point{}, draw.Src)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, nil); err != nil {
		return err
	}
	name, err := covers.Save(dir, buf.Bytes())
	if err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE works SET cover_path = ?1 WHERE id = (
		SELECT min(w.id) FROM works w JOIN library_entries e ON e.work_id = w.id WHERE e.user_id = ?2 AND w.created_by = ?2)`, name, userID)
	if err != nil {
		return err
	}
	// And their first person a photo.
	if name, err = covers.SavePhoto(dir, buf.Bytes(), nil); err != nil {
		return err
	}
	_, err = d.ExecContext(ctx, `UPDATE people SET photo_path = ?1 WHERE id = (SELECT min(id) FROM people WHERE user_id = ?2 AND deleted_at IS NULL)`, name, userID)
	return err
}

// moveIDs gives each table's rows IDs in a range of their own, from
// idBase on, and follows them in every foreign key, in change_log, and
// in the JSON that holds row IDs (a column that starts holding them
// needs a line here, or the sweep's requests go stale).
// The triggers are dropped while it runs, so the move isn't logged.
func moveIDs(ctx context.Context, d *sql.DB) error {
	c, err := d.Conn(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	q := func(query string, args ...any) ([][]string, error) {
		rows, err := c.QueryContext(ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		cols, _ := rows.Columns()
		var out [][]string
		for rows.Next() {
			vals := make([]sql.NullString, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				return nil, err
			}
			row := make([]string, len(cols))
			for i, v := range vals {
				row[i] = v.String
			}
			out = append(out, row)
		}
		return out, rows.Err()
	}

	tables, err := q(`SELECT m.name FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table' AND m.name NOT LIKE 'sqlite_%' AND p.name = 'id' AND p.pk = 1 AND p.type = 'INTEGER'
		ORDER BY m.name`)
	if err != nil {
		return err
	}
	offset := map[string]int64{}
	for i, t := range tables {
		offset[t[0]] = idBase + int64(i+1)*idStride
	}
	triggers, err := q(`SELECT name, sql FROM sqlite_master WHERE type = 'trigger'`)
	if err != nil {
		return err
	}
	if _, err := c.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		return err
	}
	var stmts []string
	for _, tr := range triggers {
		stmts = append(stmts, `DROP TRIGGER "`+tr[0]+`"`)
	}
	all, err := q(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`)
	if err != nil {
		return err
	}
	for _, t := range all {
		table := t[0]
		cols := map[string]int64{} // column → offset of the table it names
		if off, ok := offset[table]; ok {
			cols["id"] = off
		}
		fks, err := q(`SELECT "from", "table", coalesce("to", 'id') FROM pragma_foreign_key_list(?)`, table)
		if err != nil {
			return err
		}
		for _, fk := range fks {
			if off, ok := offset[fk[1]]; ok && fk[2] == "id" {
				cols[fk[0]] = off
			}
		}
		for col, off := range cols {
			stmts = append(stmts, fmt.Sprintf(`UPDATE "%s" SET "%s" = "%s" + %d WHERE "%s" IS NOT NULL`, table, col, col, off, col))
			// The logged copies of the row, which undo restores from.
			for _, side := range []string{"before", "after"} {
				stmts = append(stmts, fmt.Sprintf(`UPDATE change_log SET %[1]s = json_set(%[1]s, '$.%[2]s', json_extract(%[1]s, '$.%[2]s') + %[3]d)
					WHERE table_name = '%[4]s' AND json_type(%[1]s, '$.%[2]s') = 'integer'`, side, col, off, table))
			}
		}
		if off, ok := offset[table]; ok {
			stmts = append(stmts, fmt.Sprintf(`UPDATE change_log SET row_id = row_id + %d WHERE table_name = '%s'`, off, table))
		}
	}
	stmts = append(stmts, fmt.Sprintf(`UPDATE change_log SET user_id = user_id + %d WHERE user_id IS NOT NULL`, offset["users"]))
	// Row IDs inside JSON: an anime match's proposed season mapping.
	stmts = append(stmts, fmt.Sprintf(`UPDATE matches SET proposal = json_set(proposal, '$.seasons', json((
		SELECT json_group_array(json_set(value, '$.work_id', json_extract(value, '$.work_id') + %d))
		FROM json_each(proposal, '$.seasons')))) WHERE json_type(proposal, '$.seasons') = 'array'`, offset["works"]))
	for _, tr := range triggers {
		stmts = append(stmts, tr[1])
	}
	for _, s := range stmts {
		if _, err := c.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("%s: %w", s, err)
		}
	}
	if _, err := c.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		return err
	}
	bad, err := q(`SELECT "table" FROM pragma_foreign_key_check`)
	if err != nil {
		return err
	}
	if len(bad) > 0 {
		return fmt.Errorf("foreign keys broken in %v", bad)
	}
	return nil
}

// digest hashes every table's rows. Timestamps count only as set or
// not, in change_log's before and after too: the clock moves between two
// runs of the same request.
func digest(ctx context.Context, d *sql.DB) (map[string]string, error) {
	rows, err := d.QueryContext(ctx, `SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		tables = append(tables, n)
	}
	rows.Close()
	out := map[string]string{}
	for _, t := range tables {
		rows, err := d.QueryContext(ctx, `SELECT * FROM "`+t+`" ORDER BY rowid`)
		if err != nil {
			return nil, err
		}
		cols, _ := rows.Columns()
		h := sha256.New()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return nil, err
			}
			for i, v := range vals {
				switch c := cols[i]; {
				case isTimeColumn(c):
					v = v != nil
				case t == "change_log" && (c == "before" || c == "after") && v != nil:
					if v, err = maskTimes(v); err != nil {
						rows.Close()
						return nil, err
					}
				}
				fmt.Fprintf(h, "%q;", fmt.Sprint(v))
			}
			h.Write([]byte{'\n'})
		}
		rows.Close()
		out[t] = hex.EncodeToString(h.Sum(nil))
	}
	return out, nil
}

func isTimeColumn(c string) bool {
	return c == "at" || strings.HasSuffix(c, "_at") || c == "run_after"
}

// maskTimes is a logged row's JSON with its timestamps reduced to set or not.
func maskTimes(v any) (any, error) {
	var row map[string]any
	if err := json.Unmarshal([]byte(fmt.Sprint(v)), &row); err != nil {
		return nil, err
	}
	for c, x := range row {
		if isTimeColumn(c) {
			row[c] = x != nil
		}
	}
	b, err := json.Marshal(row) // sorts the keys
	return string(b), err
}

func changed(a, b map[string]string) []string {
	var out []string
	for _, t := range slices.Sorted(maps.Keys(a)) {
		if a[t] != b[t] {
			out = append(out, t)
		}
	}
	return out
}

func rowIDs(ctx context.Context, d *sql.DB) (map[int64]bool, error) {
	rows, err := d.QueryContext(ctx, `SELECT m.name FROM sqlite_master m JOIN pragma_table_info(m.name) p
		WHERE m.type = 'table' AND p.name = 'id' AND p.pk = 1 AND p.type = 'INTEGER'`)
	if err != nil {
		return nil, err
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			return nil, err
		}
		tables = append(tables, n)
	}
	rows.Close()
	out := map[int64]bool{}
	for _, t := range tables {
		rows, err := d.QueryContext(ctx, `SELECT id FROM "`+t+`"`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = true
		}
		rows.Close()
	}
	return out, nil
}

// sweepApp is the app on a fresh copy of the fixture, with every optional
// part configured so no route is off.
type sweepApp struct {
	h http.Handler
	d *sql.DB
}

func (f *sweepFixture) app(t *testing.T) *sweepApp {
	t.Helper()
	path := filepath.Join(t.TempDir(), "butaca.db")
	b, err := os.ReadFile(f.golden)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := db.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &sweepApp{d: d, h: New(fullConfig(t, d, f.ids, f.coversDir))}
}

// fullConfig is the app on d with every optional part configured, so no
// route is off.
func fullConfig(t *testing.T, d *sql.DB, ids *pid.Codec, coversDir string) Config {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := &store.Store{DB: d}
	q := &jobs.Queue{DB: d}
	auth, err := oauth.New(oauth.Config{
		DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs:  []string{"https://claude.ai/api/mcp/auth_callback"},
		AllowedLogins: []string{sweepVictim, sweepAttacker}, MCPLogins: []string{sweepVictim, sweepAttacker}, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	sources := []provider.Source{&fakeSource{}}
	return Config{
		DB: d, IDs: ids, AllowedLogins: []string{sweepVictim, sweepAttacker}, Log: log, Version: "test", Now: testNow,
		Sources: sources,
		Covers:  covers.New(coversDir, "", log),
		Matcher: &match.Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: sources, Log: log},
		Steam:   &steamsync.Syncer{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Log: log, Now: testNow},
		OAuth:   auth,
	}
}

func (a *sweepApp) do(method, path, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if method == http.MethodGet {
		if body != "" {
			path += "?" + body
		}
		r = httptest.NewRequest(method, "https://butaca.example.ts.net"+path, nil)
	} else {
		r = httptest.NewRequest(method, "https://butaca.example.ts.net"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	r.Header.Set(loginHeader, sweepAttacker)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w
}

type routeList []string

func (l *routeList) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	*l = append(*l, pattern)
}

// values reads the IDs a route needs for one user.
func (f *sweepFixture) values(t *testing.T, d *sql.DB, r sweepRoute, login string) map[string]string {
	t.Helper()
	out := map[string]string{}
	if r.ids == "" {
		return out
	}
	rows, err := d.QueryContext(t.Context(), r.ids, f.users[login])
	if err != nil {
		t.Fatalf("ids: %v", err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	if !rows.Next() {
		t.Fatalf("ids: no row for %s; the demo library needs one", login)
	}
	vals := make([]any, len(cols))
	ptrs := make([]any, len(cols))
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	if err := rows.Scan(ptrs...); err != nil {
		t.Fatal(err)
	}
	for i, c := range cols {
		switch v := vals[i].(type) {
		case int64:
			if rawCols[c] {
				out[c] = strconv.FormatInt(v, 10)
			} else {
				out[c] = f.ids.Encode(v)
			}
		case string:
			out[c] = v
		default:
			t.Fatalf("ids: column %s is %T", c, v)
		}
	}
	return out
}

// fill puts values into a pattern's path and a form.
func fill(t *testing.T, pattern, form string, v map[string]string) (method, path, body string) {
	t.Helper()
	method, path, _ = strings.Cut(pattern, " ")
	sub := func(s string) string {
		return wildcardRE.ReplaceAllStringFunc(s, func(m string) string {
			name := m[1 : len(m)-1]
			val, ok := v[name]
			if !ok {
				t.Fatalf("%s: no value for %s", pattern, name)
			}
			return val
		})
	}
	path = strings.TrimSuffix(sub(path), "{$}")
	return method, path, sub(form)
}

// digits finds runs of digits, wherever they are ("_p8150000002" too).
var digits = regexp.MustCompile(`\d+`)

// leaked returns the row IDs that appear in a response as integers.
func (f *sweepFixture) leaked(w *httptest.ResponseRecorder) []string {
	var out []string
	for _, m := range digits.FindAllString(w.Body.String()+" "+w.Header().Get("Location"), -1) {
		if n, _ := strconv.ParseInt(m, 10, 64); f.moved[n] && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	return out
}

func TestRouteSweep(t *testing.T) {
	t.Parallel()
	f := loadSweepFixture(t)

	// Every registered route is in the table, and only those.
	var registered routeList
	(&server{}).routes(&registered)
	byPattern := map[string]sweepRoute{}
	for _, r := range sweepRoutes {
		if _, dup := byPattern[r.pattern]; dup {
			t.Errorf("%s is in sweepRoutes twice", r.pattern)
		}
		byPattern[r.pattern] = r
	}
	for _, p := range registered {
		if _, ok := byPattern[p]; !ok {
			t.Errorf("route %q isn't in sweepRoutes: add how to call it", p)
		}
	}
	for p := range byPattern {
		if !slices.Contains(registered, p) {
			t.Errorf("sweepRoutes has %q, which isn't registered", p)
		}
	}

	read := f.app(t)
	missing := f.ids.Encode(1) // no row has ID 1 once IDs are moved
	robin := f.users[sweepAttacker]
	if l := unsaid(t, read.d, robin, 0); len(l) > 0 {
		t.Errorf("the demo library's history has changes it doesn't put into words: %v", l)
	}
	var lastChange int64
	if err := read.d.QueryRowContext(t.Context(), `SELECT max(id) FROM change_log`).Scan(&lastChange); err != nil {
		t.Fatal(err)
	}
	for _, r := range sweepRoutes {
		if !slices.Contains(registered, r.pattern) || r.pattern == "/" {
			continue
		}
		t.Run(r.pattern, func(t *testing.T) {
			t.Parallel()
			own := f.values(t, read.d, r, sweepAttacker)
			theirs := f.values(t, read.d, r, sweepVictim)
			method, path, body := fill(t, r.pattern, r.form, own)
			want := r.want
			if want == 0 {
				want = map[string]int{"GET": http.StatusOK, "POST": http.StatusSeeOther}[method]
			}

			// Robin's own request works, a GET changes nothing, and no ID
			// goes out as an integer.
			a := f.app(t)
			w := a.do(method, path, body)
			if w.Code != want {
				t.Fatalf("%s %s %s: %d, want %d\n%s", method, path, body, w.Code, want, pageMessage(w.Body.String()))
			}
			if method == http.MethodGet {
				// A back link from the query stays on the site.
				probe := "back=https%3A%2F%2Fevil.example%2F"
				if body != "" {
					probe = body + "&" + probe
				}
				if strings.Contains(a.do(method, path, probe).Body.String(), "evil.example") {
					t.Errorf("a back link from the query leads off the site")
				}
				d, err := digest(t.Context(), a.d)
				if err != nil {
					t.Fatal(err)
				}
				if c := changed(f.digest, d); len(c) > 0 {
					t.Errorf("GET changed %v", c)
				}
			}
			if l := unsaid(t, a.d, robin, lastChange); len(l) > 0 {
				t.Errorf("the history doesn't put its changes into words: %v", l)
			}
			if l := f.leaked(w); len(l) > 0 && r.leaks == "" {
				t.Errorf("row IDs as integers: %v", l)
			}
			if l := sameTabOffsite(w.Body.String()); len(l) > 0 {
				t.Errorf("links off the site open in Butaca's tab or send a referrer: %v", l)
			}

			// Each ID swapped for alex's acts like an ID that names nothing.
			_, rawPath, _ := strings.Cut(r.pattern, " ")
			for _, col := range slices.Sorted(maps.Keys(own)) {
				missing := missing
				if m, ok := r.missing[col]; ok {
					missing = m
				} else if rawCols[col] {
					continue
				}
				if own[col] == theirs[col] {
					t.Fatalf("%s: alex and robin share row %s; select one only alex can reach", col, own[col])
				}
				try := func(val string) (*httptest.ResponseRecorder, map[string]string) {
					v := maps.Clone(own)
					v[col] = val
					m, p, b := fill(t, r.pattern, r.form, v)
					a := f.app(t)
					w := a.do(m, p, b)
					d, err := digest(t.Context(), a.d)
					if err != nil {
						t.Fatal(err)
					}
					return w, d
				}
				wt, dt := try(theirs[col])
				wm, dm := try(missing)
				if strings.Contains(rawPath, "{"+col+"}") && wt.Code != http.StatusNotFound {
					t.Errorf("alex's %s in the path: %d, want 404", col, wt.Code)
				}
				if wt.Code != wm.Code {
					t.Errorf("alex's %s: %d; a missing one: %d", col, wt.Code, wm.Code)
				}
				if c := changed(dm, dt); len(c) > 0 {
					t.Errorf("alex's %s changed %v, which a missing one doesn't", col, c)
				}
				// A 404 writes nothing, not even what alex's ID and a
				// missing one would both write.
				if c := changed(f.digest, dm); wm.Code == http.StatusNotFound && len(c) > 0 {
					t.Errorf("a missing %s: 404, but changed %v", col, c)
				}
				norm := func(w *httptest.ResponseRecorder, id string) string {
					return strings.ReplaceAll(w.Body.String()+w.Header().Get("Location"), id, "ID")
				}
				if norm(wt, theirs[col]) != norm(wm, missing) {
					t.Errorf("alex's %s: the response differs from a missing one's", col)
				}
			}
		})
	}
}

// unsaid lists the changes to the user's own rows after change since
// that their entries' histories tell by the bare headline ("Changed"),
// which Undo would reverse on trust. A catalog refresh's are left out:
// most of what it changes isn't the history's to show.
func unsaid(t *testing.T, d *sql.DB, userID, since int64) []string {
	t.Helper()
	st := &store.Store{DB: d}
	entries, err := st.DB.QueryContext(t.Context(), `SELECT id FROM library_entries WHERE user_id = ?`, userID)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for entries.Next() {
		var id int64
		if err := entries.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	entries.Close()
	p := i18n.For(i18n.Default)
	var out []string
	for _, id := range ids {
		changes, err := st.History(t.Context(), userID, id)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			if c.ID <= since || c.Op != "update" || c.Table == "works" {
				continue
			}
			l := describeChange(p, c)
			if len(l.Details) == 0 && l.Text == describeChange(p, store.Change{Table: c.Table, Op: c.Op, Label: c.Label}).Text {
				var fields []string
				for _, f := range c.Fields {
					fields = append(fields, f.Field)
				}
				out = append(out, fmt.Sprintf("%s %v", c.Table, fields))
			}
		}
	}
	return out
}

var offsiteRE = regexp.MustCompile(`<a\s[^>]*href="https?://[^"]*"[^>]*>`)

// sameTabOffsite returns the links to other sites that don't open in a
// new tab without a referrer.
func sameTabOffsite(body string) []string {
	var out []string
	for _, a := range offsiteRE.FindAllString(body, -1) {
		if !strings.Contains(a, `target="_blank"`) || !strings.Contains(a, `rel="noreferrer"`) {
			out = append(out, a)
		}
	}
	return out
}

var titleRE = regexp.MustCompile(`(?s)<title>(.*?)</title>.*?<main[^>]*>(.*?)</main>`)

// pageMessage is a page's title and main text, for failure messages.
func pageMessage(body string) string {
	m := titleRE.FindStringSubmatch(body)
	if m == nil {
		return body
	}
	text := regexp.MustCompile(`<[^>]+>`).ReplaceAllString(m[2], " ")
	return m[1] + ": " + strings.Join(strings.Fields(text), " ")
}

// Queries for rows of the user's (?1) that sweepRoutes share.
const (
	anyEntry   = `SELECT id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	lastSeason = `SELECT e.id, s.id AS season FROM library_entries e JOIN works s ON s.parent_id = e.work_id AND s.deleted_at IS NULL AND s.is_custom = 1
		WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND s.sort_index = (SELECT max(o.sort_index) FROM works o WHERE o.parent_id = s.parent_id AND o.deleted_at IS NULL)
			AND NOT EXISTS (SELECT 1 FROM passes p WHERE p.season_work_id = s.id AND p.deleted_at IS NULL) ORDER BY e.id LIMIT 1`
	showEntry = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.type = 'show' AND w.created_by = ?1 ORDER BY e.id LIMIT 1`
	gameEntry = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND w.type = 'board_game' ORDER BY e.id LIMIT 1`
	backlog2  = `SELECT a.id, b.id AS before FROM library_entries a JOIN works aw ON aw.id = a.work_id
		JOIN library_entries b ON b.user_id = a.user_id AND b.in_backlog = 1 AND b.deleted_at IS NULL AND b.id <> a.id JOIN works bw ON bw.id = b.work_id AND bw.type = aw.type
		WHERE a.user_id = ?1 AND a.in_backlog = 1 AND a.deleted_at IS NULL ORDER BY a.id, b.id LIMIT 1`
	anyPass   = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL ORDER BY p.id LIMIT 1`
	openPass  = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL AND p.status = 'in_progress' ORDER BY p.id LIMIT 1`
	wholePass = `SELECT p.id FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works w ON w.id = e.work_id
		WHERE e.user_id = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL AND p.season_work_id IS NULL AND w.type = 'show'
			AND EXISTS (SELECT 1 FROM works s WHERE s.parent_id = w.id AND s.deleted_at IS NULL) ORDER BY p.id LIMIT 1`
	wholeSplit = `SELECT p.id, s.id AS season FROM passes p JOIN library_entries e ON e.id = p.entry_id JOIN works s ON s.parent_id = e.work_id AND s.deleted_at IS NULL
		WHERE e.user_id = ?1 AND s.created_by = ?1 AND p.deleted_at IS NULL AND e.deleted_at IS NULL AND p.season_work_id IS NULL ORDER BY p.id, s.sort_index LIMIT 1`
	anyPlay   = `SELECT p.id FROM plays p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.deleted_at IS NULL ORDER BY p.id LIMIT 1`
	anyAct    = `SELECT a.id FROM activity a JOIN library_entries e ON e.id = a.entry_id WHERE e.user_id = ?1 AND a.deleted_at IS NULL ORDER BY a.id LIMIT 1`
	anyRec    = `SELECT r.id FROM recommendations r JOIN library_entries e ON e.id = r.entry_id WHERE e.user_id = ?1 AND r.deleted_at IS NULL ORDER BY r.id LIMIT 1`
	entryTag  = `SELECT et.entry_id AS id, et.tag_id AS tag FROM entry_tags et JOIN tags t ON t.id = et.tag_id WHERE t.user_id = ?1 AND t.deleted_at IS NULL ORDER BY 1, 2 LIMIT 1`
	entryEdit = `SELECT c.row_id AS id, c.id AS change FROM change_log c WHERE c.user_id = ?1 AND c.table_name = 'library_entries' AND c.op = 'update'
		AND c.before ->> 'work_id' = c.after ->> 'work_id' ORDER BY c.id LIMIT 1`
	anyView = `SELECT id FROM saved_views WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	anyColl = `SELECT id FROM collections WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	// A shared series only the user reads (sweepSeries), and its next entry.
	ownSeries = `SELECT c.id FROM collections c WHERE c.user_id IS NULL AND c.name LIKE 'Sweep Saga %'
		AND EXISTS (SELECT 1 FROM collection_works cw JOIN library_entries e ON e.work_id = cw.work_id WHERE cw.collection_id = c.id AND e.user_id = ?1)
		ORDER BY c.id LIMIT 1`
	seriesNext = `SELECT cw.work_id AS id FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE c.user_id IS NULL AND c.name LIKE 'Sweep Saga %' AND cw.number = '2'
		AND EXISTS (SELECT 1 FROM collection_works v JOIN library_entries e ON e.work_id = v.work_id WHERE v.collection_id = c.id AND e.user_id = ?1)
		ORDER BY 1 LIMIT 1`
	// That next entry with its series.
	seriesWork = `SELECT cw.collection_id AS id, cw.work_id AS work FROM collection_works cw JOIN collections c ON c.id = cw.collection_id
		WHERE c.user_id IS NULL AND c.name LIKE 'Sweep Saga %' AND cw.number = '2'
		AND EXISTS (SELECT 1 FROM collection_works v JOIN library_entries e ON e.work_id = v.work_id WHERE v.collection_id = c.id AND e.user_id = ?1)
		ORDER BY 1 LIMIT 1`
	collWork    = `SELECT cw.collection_id AS id, cw.work_id AS work FROM collection_works cw JOIN collections c ON c.id = cw.collection_id JOIN works w ON w.id = cw.work_id WHERE c.user_id = ?1 AND c.deleted_at IS NULL AND w.created_by = ?1 ORDER BY 1, 2 LIMIT 1`
	twoPeople   = `SELECT a.id, b.id AS "from" FROM people a JOIN people b ON b.user_id = a.user_id AND b.id <> a.id AND b.deleted_at IS NULL WHERE a.user_id = ?1 AND a.deleted_at IS NULL ORDER BY a.id, b.id LIMIT 1`
	anyPerson   = `SELECT id FROM people WHERE user_id = ?1 AND deleted_at IS NULL ORDER BY id LIMIT 1`
	trashed     = `SELECT id FROM library_entries WHERE user_id = ?1 AND deleted_at IS NOT NULL AND merged_into IS NULL ORDER BY id LIMIT 1`
	reviewItem  = `SELECT id FROM matches WHERE user_id = ?1 AND status = 'review' ORDER BY id LIMIT 1`
	reviewFilm  = `SELECT id FROM matches WHERE user_id = ?1 AND status = 'review' AND json_extract(hints, '$.key') LIKE 'movie:%' ORDER BY id LIMIT 1`
	reviewAnime = `SELECT id, json_extract(proposal, '$.seed') AS seed,
		json_extract(proposal, '$.seasons[0].work_id') AS s1, json_extract(proposal, '$.seasons[0].anilist') AS anilist1,
		json_extract(proposal, '$.seasons[1].work_id') AS s2, json_extract(proposal, '$.seasons[1].anilist') AS anilist2
		FROM matches WHERE user_id = ?1 AND status = 'review' AND proposal IS NOT NULL ORDER BY id LIMIT 1`
	grant        = `SELECT id FROM oauth_grants WHERE user_id = ?1 ORDER BY id LIMIT 1`
	ranked       = `SELECT r.year, w.type, r.entry_id AS id FROM year_ranks r JOIN library_entries e ON e.id = r.entry_id JOIN works w ON w.id = e.work_id WHERE r.user_id = ?1 ORDER BY r.year DESC, r.rank LIMIT 1`
	steamApp     = `SELECT app_id AS app FROM steam_games WHERE user_id = ?1 AND ignored_at IS NULL AND matched_at IS NULL ORDER BY app_id LIMIT 1`
	providerFilm = `SELECT e.id FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ?1 AND e.deleted_at IS NULL
		AND w.type = 'movie' AND w.is_custom = 0 AND w.external_ids ->> '$.tmdb' IS NOT 101 ORDER BY e.id LIMIT 1`
	photo = `SELECT photo_path AS name FROM people WHERE user_id = ?1 AND photo_path IS NOT NULL ORDER BY id LIMIT 1`
	cover = `SELECT cover_path AS name FROM works w JOIN library_entries e ON e.work_id = w.id WHERE e.user_id = ?1 AND w.created_by = ?1 AND w.cover_path IS NOT NULL ORDER BY w.id LIMIT 1`
)

// sweepRoutes is every route the app registers, in routes.go's order.
var sweepRoutes = []sweepRoute{
	{pattern: "GET /{$}"},
	{pattern: "GET /manifest.webmanifest"},
	{pattern: "GET /sw.js"},
	{pattern: "GET /offline"},

	{pattern: "GET /add", form: "type=movie&q=Northbound&src=tmdb"},
	{pattern: "GET /add/local", form: "type=movie&q=North"},
	{pattern: "POST /add", form: "type=movie&title=A+Sweep+Film&release_y=2020"},
	{pattern: "POST /add/catalog", form: "type=movie&source=tmdb&id=101&title=Northbound"},
	{pattern: "GET /add/thumb", want: http.StatusNotFound}, // needs a signed URL from a search
	{pattern: "GET /covers/{name}", ids: cover, missing: map[string]string{"name": "aaaaaaaaaaaaaaaaaaaaaaaaaa.jpg"}},
	{pattern: "GET /photos/{name}", ids: photo, missing: map[string]string{"name": "aaaaaaaaaaaaaaaaaaaaaaaaaa.jpg"}},
	{pattern: "GET /share", form: "text=https://www.themoviedb.org/movie/101"},
	{pattern: "POST /share", form: "type=movie&source=tmdb&id=101"},

	{pattern: "GET /entries/{id}", ids: anyEntry},
	{pattern: "GET /entries/{id}/edit", ids: anyEntry},
	{pattern: "POST /entries/{id}/edit", ids: anyEntry, form: "title=Renamed&release_y=2020"},
	{pattern: "GET /entries/{id}/delete", ids: anyEntry},
	{pattern: "POST /entries/{id}/delete", ids: anyEntry},
	{pattern: "POST /entries/{id}/backlog", ids: anyEntry, form: "on=1"},
	{pattern: "POST /entries/{id}/move", ids: backlog2, form: "before={before}&js=1", want: http.StatusNoContent},
	{pattern: "POST /entries/{id}/score", ids: gameEntry, form: "score=7"},
	{pattern: "POST /entries/{id}/seasons", ids: showEntry},
	{pattern: "POST /entries/{id}/seasons/{season}/remove", ids: lastSeason},
	{pattern: "GET /entries/{id}/log", ids: anyEntry},
	{pattern: "POST /entries/{id}/log", ids: anyEntry, form: "status=done&finished_y=2026&score=8"},
	{pattern: "GET /entries/{id}/start", ids: gameEntry},
	{pattern: "POST /entries/{id}/start", ids: gameEntry, form: "started_today=1&started_y=2026&notes=Again"},
	{pattern: "POST /entries/{id}/still", ids: anyEntry},
	{pattern: "POST /entries/{id}/activity", ids: anyEntry, form: "date_y=2026&note=Again"},
	{pattern: "POST /entries/{id}/recommendations", ids: anyEntry, form: "people=Sam&date_y=2026"},
	{pattern: "POST /entries/{id}/tags", ids: anyEntry, form: "tag=sweep"},
	{pattern: "POST /entries/{id}/tags/{tag}/remove", ids: entryTag},
	{pattern: "GET /entries/{id}/match", ids: providerFilm, form: "q=Northbound&src=tmdb"},
	{pattern: "POST /entries/{id}/match", ids: providerFilm, form: "source=tmdb&work=101"},
	{pattern: "POST /entries/{id}/refresh", ids: providerFilm},
	{pattern: "GET /entries/{id}/history", ids: anyEntry},
	{pattern: "GET /entries/{id}/history/{change}/undo", ids: entryEdit},
	{pattern: "POST /entries/{id}/history/{change}/undo", ids: entryEdit},
	{pattern: "POST /entries/{id}/undo", ids: entryEdit, form: "from={change}&to={change}"},
	{pattern: "POST /entries/{id}/plays", ids: gameEntry, form: "date=2026-10-01&outcome=competitive&won=1&player=Sam&winner=Sam"},
	{pattern: "GET /plays/{id}/delete", ids: anyPlay},
	{pattern: "POST /plays/{id}/delete", ids: anyPlay},

	{pattern: "GET /passes/{id}/edit", ids: anyPass},
	{pattern: "POST /passes/{id}/edit", ids: anyPass, form: "status=done&finished_y=2026&score=6"},
	{pattern: "GET /passes/{id}/delete", ids: anyPass},
	{pattern: "POST /passes/{id}/delete", ids: anyPass},
	{pattern: "GET /passes/{id}/finish", ids: openPass},
	{pattern: "POST /passes/{id}/finish", ids: openPass, form: "score=9"},
	{pattern: "POST /passes/{id}/status", ids: openPass, form: "status=paused"},
	{pattern: "GET /passes/{id}/split", ids: wholePass},
	{pattern: "POST /passes/{id}/split", ids: wholeSplit, form: "season={season}"},

	{pattern: "GET /activity/{id}/delete", ids: anyAct},
	{pattern: "POST /activity/{id}/delete", ids: anyAct},
	{pattern: "GET /recommendations/{id}/delete", ids: anyRec},
	{pattern: "POST /recommendations/{id}/delete", ids: anyRec},

	{pattern: "GET /library", form: "status=done&type=movie"},
	{pattern: "POST /views", form: "name=Sweep&query=status%3Ddone"},
	{pattern: "GET /views/{id}/delete", ids: anyView},
	{pattern: "POST /views/{id}/delete", ids: anyView},
	{pattern: "GET /year/{year}/rank/{type}", ids: ranked},
	{pattern: "POST /year/{year}/rank/{type}/{id}/add", ids: ranked},
	{pattern: "POST /year/{year}/rank/{type}/{id}/remove", ids: ranked},
	{pattern: "POST /year/{year}/rank/{type}/{id}/move", ids: ranked, form: "move=down"},
	{pattern: "GET /backlog"},
	{pattern: "GET /stats"},
	{pattern: "GET /stats/all"},
	{pattern: "GET /stats/{year}", ids: `SELECT 2025 AS year WHERE ?1`},
	{pattern: "GET /rate"},
	{pattern: "POST /rate", form: "card=_p{pass}&score=7", ids: `SELECT p.id AS pass FROM passes p JOIN library_entries e ON e.id = p.entry_id WHERE e.user_id = ?1 AND p.score IS NULL AND p.status = 'done' AND p.deleted_at IS NULL ORDER BY p.id LIMIT 1`},

	{pattern: "GET /collections"},
	{pattern: "POST /collections", form: "name=Sweep&kind=custom"},
	{pattern: "GET /collections/new"},
	{pattern: "GET /collections/{id}", ids: anyColl},
	{pattern: "POST /collections/{id}/edit", ids: anyColl, form: "name=Renamed&kind=custom"},
	{pattern: "GET /collections/{id}/delete", ids: anyColl},
	{pattern: "POST /collections/{id}/delete", ids: anyColl},
	{pattern: "POST /collections/{id}/follow", ids: ownSeries, form: "follow=0"},
	{pattern: "POST /collections/{id}/works/{work}/move", ids: collWork, form: "dir=down"},
	{pattern: "POST /collections/{id}/works/{work}/remove", ids: collWork},
	{pattern: "POST /collections/{id}/works/{work}/track", ids: seriesWork, form: "then=backlog"},
	{pattern: "POST /entries/{id}/collections", ids: anyEntry, form: "name=Sweep"},

	{pattern: "GET /people"},
	{pattern: "POST /people", form: "name=Quinn"},
	{pattern: "GET /people/new"},
	{pattern: "GET /people/{id}", ids: anyPerson},
	{pattern: "POST /people/{id}/edit", ids: anyPerson, form: "name=Renamed"},
	{pattern: "POST /people/{id}/merge", ids: twoPeople, form: "from={from}"},
	{pattern: "GET /people/{id}/delete", ids: anyPerson},
	{pattern: "POST /people/{id}/delete", ids: anyPerson},

	{pattern: "GET /trash"},
	{pattern: "POST /trash/restore", ids: trashed, form: "kind=entry&id={id}"},

	{pattern: "GET /review"},
	{pattern: "POST /review/match"},
	{pattern: "GET /review/{id}", ids: reviewItem},
	{pattern: "POST /review/{id}/pick", ids: reviewFilm, form: "source=tmdb&work=101"},
	{pattern: "POST /review/{id}/keep", ids: reviewItem},
	{pattern: "POST /review/{id}/seasons", ids: reviewAnime, form: "seed={seed}&season_{s1}={anilist1}&season_{s2}={anilist2}"},

	{pattern: "GET /settings"},
	{pattern: "POST /settings", form: "locale=ca"},
	{pattern: "POST /settings/steam", form: "steam_id="},
	{pattern: "POST /settings/steam/sync"},
	{pattern: "POST /settings/connections/{id}/revoke", ids: grant},

	{pattern: "GET /oauth/authorize", form: "response_type=code&client_id=c1&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256&state=s"},
	{pattern: "POST /oauth/authorize", form: "response_type=code&client_id=c1&redirect_uri=https%3A%2F%2Fclaude.ai%2Fapi%2Fmcp%2Fauth_callback&code_challenge=aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa&code_challenge_method=S256&state=s&decision=deny"},

	{pattern: "GET /steam", want: http.StatusSeeOther},
	{pattern: "GET /inbox"},
	{pattern: "POST /inbox/{id}/backlog", ids: anyEntry},
	{pattern: "POST /inbox/{id}/skip", ids: anyEntry},
	{pattern: "POST /inbox/series/{id}/track", ids: seriesNext, form: "then=backlog"},
	{pattern: "POST /inbox/series/{id}/skip", ids: ownSeries},
	{pattern: "POST /inbox/series/{id}/unfollow", ids: ownSeries},
	{pattern: "POST /steam/{app}/track", ids: steamApp, form: "then=start"},
	{pattern: "POST /steam/{app}/ignore", ids: steamApp, form: "ignore=1"},

	{pattern: "GET /export/{format}", ids: `SELECT 'json' AS format WHERE ?1`, leaks: "the export is the user's rows, keys and all"},

	{pattern: "/"},
}
