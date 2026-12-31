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
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/demo"
	"github.com/mechie/butaca/internal/demostores"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/refresh"
	"github.com/mechie/butaca/internal/steamsync"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/storesync"
	"github.com/mechie/butaca/kit/oauth"
)

// sweepFixture is the seeded database the sweep copies for each request.
type sweepFixture struct {
	golden    string // path of the seeded database, closed
	coversDir string
	ids       *pid.Codec
	users     map[string]int64  // login → user ID
	digest    map[string]string // exactDigest's
	moved     map[int64]bool    // every row ID in the database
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

// sweepCollection gives a user a collection of three custom works, room
// to move one twice.
func sweepCollection(ctx context.Context, st *store.Store, userID int64) error {
	for _, title := range []string{"Sweep Shelf A", "Sweep Shelf B", "Sweep Shelf C"} {
		id, err := st.AddEntry(ctx, userID, store.NewEntry{Type: "book", Title: title})
		if err != nil {
			return err
		}
		if err := st.CollectEntry(ctx, userID, id, "Sweep Shelf", "custom"); err != nil {
			return err
		}
	}
	return nil
}

// sweepDir holds the fixture's files for the whole run; TestMain
// removes it.
var sweepDir string

var sharedSweepFixture = sync.OnceValues(func() (*sweepFixture, error) {
	dir, err := os.MkdirTemp("", "butaca-sweep-")
	if err != nil {
		return nil, err
	}
	sweepDir = dir
	return newSweepFixture(context.Background(), dir)
})

func TestMain(m *testing.M) {
	code := m.Run()
	if sweepDir != "" {
		os.RemoveAll(sweepDir)
	}
	os.Exit(code)
}

// loadSweepFixture is the fixture, built once per run: tests only read
// it, and each app runs on its own copy of the database.
func loadSweepFixture(t testing.TB) *sweepFixture {
	t.Helper()
	f, err := sharedSweepFixture()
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
		if err := sweepCollection(ctx, st, u.ID); err != nil {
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
		// And a token, never used.
		if _, err := d.ExecContext(ctx, `INSERT INTO oauth_grants (user_id, name, token_tail, scope, resource, created_at, expires_at)
			VALUES (?, 'Laptop', 'Ab3x', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-24T11:00:00Z', '9999-12-31T23:59:59Z')`, u.ID); err != nil {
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
	if f.digest, err = exactDigest(ctx, g); err != nil {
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
// idBase on, and follows them in every foreign key, in change_log, in the
// changes agent_actions names, and in the JSON that holds row IDs (a column that starts holding them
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
	stmts = append(stmts, fmt.Sprintf(`UPDATE change_log SET user_id = user_id + %d WHERE user_id IS NOT NULL`, offset["users"]),
		fmt.Sprintf(`UPDATE change_log SET entry_id = entry_id + %d WHERE entry_id IS NOT NULL`, offset["library_entries"]))
	// The changes each action of an assistant's names, without a foreign key.
	stmts = append(stmts, fmt.Sprintf(`UPDATE agent_actions SET first_change = first_change + %[1]d, last_change = last_change + %[1]d,
		undo_first = undo_first + %[1]d, undo_last = undo_last + %[1]d`, offset["change_log"]))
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
	return hashTables(ctx, d, true)
}

// exactDigest hashes every table's rows as they are, timestamps too: to
// compare with the fixture, which a request that writes nothing leaves
// exactly as it was.
func exactDigest(ctx context.Context, d *sql.DB) (map[string]string, error) {
	return hashTables(ctx, d, false)
}

func hashTables(ctx context.Context, d *sql.DB, maskTime bool) (map[string]string, error) {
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	out := map[string]string{}
	var buf []byte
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
				case !maskTime:
				case isTimeColumn(c):
					v = v != nil
				case t == "change_log" && (c == "before" || c == "after") && v != nil:
					if v, err = maskTimes(v); err != nil {
						rows.Close()
						return nil, err
					}
				}
				buf = appendValue(buf[:0], v)
				h.Write(buf)
			}
			h.Write([]byte{'\n'})
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		rows.Close()
		out[t] = hex.EncodeToString(h.Sum(nil))
	}
	return out, nil
}

// appendValue writes a column's value unambiguously: its kind, then its
// length where it has one.
func appendValue(b []byte, v any) []byte {
	switch v := v.(type) {
	case nil:
		return append(b, 'n')
	case int64:
		return strconv.AppendInt(append(b, 'i'), v, 10)
	case string:
		b = strconv.AppendInt(append(b, 's'), int64(len(v)), 10)
		return append(append(b, ':'), v...)
	case []byte:
		b = strconv.AppendInt(append(b, 'b'), int64(len(v)), 10)
		return append(append(b, ':'), v...)
	default:
		return fmt.Appendf(b, "%T%q", v, fmt.Sprint(v))
	}
}

func isTimeColumn(c string) bool {
	return c == "at" || strings.HasSuffix(c, "_at") || c == "run_after"
}

// masked holds maskTimes' results: every copy of the fixture logs the
// same rows, so each is decoded once per run rather than once per digest.
var masked sync.Map // raw JSON → masked JSON

// maskTimes is a logged row's JSON with its timestamps reduced to set or not.
func maskTimes(v any) (any, error) {
	raw := fmt.Sprint(v)
	if m, ok := masked.Load(raw); ok {
		return m, nil
	}
	var row map[string]any
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return nil, err
	}
	for c, x := range row {
		if isTimeColumn(c) {
			row[c] = x != nil
		}
	}
	b, err := json.Marshal(row) // sorts the keys
	if err != nil {
		return nil, err
	}
	masked.Store(raw, string(b))
	return string(b), nil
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
	if err := rows.Err(); err != nil {
		return nil, err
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
		if err := rows.Err(); err != nil {
			return nil, err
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

func (f *sweepFixture) app(t testing.TB) *sweepApp {
	t.Helper()
	d := f.copyAt(t, filepath.Join(t.TempDir(), "butaca.db"))
	t.Cleanup(func() { d.Close() })
	return &sweepApp{d: d, h: New(fullConfig(t, d, f.ids, f.coversDir))}
}

// copyAt opens a fresh copy of the fixture's database at path; closing
// it is the caller's.
func (f *sweepFixture) copyAt(t testing.TB, path string) *sql.DB {
	t.Helper()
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
	return d
}

// fullConfig is the app on d with every optional part configured, so no
// route is off.
func fullConfig(t testing.TB, d *sql.DB, ids *pid.Codec, coversDir string) Config {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := &store.Store{DB: d}
	q := &jobs.Queue{DB: d}
	auth, err := oauth.New(oauth.Config{App: OAuthApp,
		DB: d, Issuer: "https://butaca-mcp.example.ts.net", AppURL: "https://butaca.example.ts.net",
		RedirectURIs:  []string{"https://claude.ai/api/mcp/auth_callback"},
		AllowedLogins: []string{sweepVictim, sweepAttacker}, Now: testNow,
	})
	if err != nil {
		t.Fatal(err)
	}
	sources := []provider.Source{&fakeSource{}}
	matcher := &match.Matcher{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: sources, Log: log}
	coverStore := covers.New(coversDir, "", log)
	refresher := &refresh.Refresher{Shared: &store.Shared{DB: st.DB}, Queue: q, Sources: sources, Covers: coverStore, Log: log, Now: testNow,
		// As serve sets it, but for the AniList source it would need.
		AnimeMoves: func(ctx context.Context, at time.Time) error {
			return q.Enqueue(ctx, match.KindAnimeMoves, "tmdb", struct{}{}, at)
		}}
	matcher.Refresh = refresher
	stores := &storesync.Syncer{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Log: log, Now: testNow}
	stores.Accounts, stores.Files = demostores.Connectors("")
	return Config{
		DB: d, IDs: ids, AllowedLogins: []string{sweepVictim, sweepAttacker}, Log: log, Version: "test", Now: testNow,
		Sources: sources,
		Covers:  coverStore,
		Refresh: refresher,
		Matcher: matcher,
		Steam:   &steamsync.Syncer{Store: st, Shared: &store.Shared{DB: st.DB}, Queue: q, Log: log, Now: testNow},
		Stores:  stores,
		OAuth:   auth,
	}
}

func (a *sweepApp) do(method, path, body string) *httptest.ResponseRecorder {
	return a.doIn("", method, path, body)
}

// doIn is do from a browser that asks for lang.
func (a *sweepApp) doIn(lang, method, path, body string) *httptest.ResponseRecorder {
	var r *http.Request
	if method == http.MethodGet {
		if body != "" {
			path += "?" + body
		}
		r = httptest.NewRequest(method, "https://butaca.example.ts.net"+path, nil)
	} else {
		r = httptest.NewRequest(method, "https://butaca.example.ts.net"+path, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if strings.HasPrefix(body, "--x\r\n") {
			r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		}
	}
	r.Header.Set(loginHeader, sweepAttacker)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if lang != "" {
		r.Header.Set("Accept-Language", lang)
	}
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w
}
