package web

import (
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/i18n"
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
// with one ID swapped for alex's, then for an ID that names no row, then
// for one that isn't an ID. They must answer alike and change the
// database alike.

const (
	sweepVictim   = alex
	sweepAttacker = "robin@example.com"
	idBase        = 8_000_000_000 // where the moved IDs start
	idStride      = 10_000_000    // each table's range
)

var wildcardRE = regexp.MustCompile(`\{([a-z0-9]+)\}`)

type routeList []string

func (l *routeList) HandleFunc(pattern string, _ func(http.ResponseWriter, *http.Request)) {
	*l = append(*l, pattern)
}

// values reads the IDs a route needs for one user.
func (f *sweepFixture) values(t testing.TB, d *sql.DB, r sweepRoute, login string) map[string]string {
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
		if err := rows.Err(); err != nil {
			t.Fatalf("ids: %v", err)
		}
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
	if strings.Contains(r.form, "{plan}") {
		rows.Close()
		row := func(c string) int64 { return vals[slices.Index(cols, c)].(int64) }
		preview := (&store.Store{DB: d}).MergeEntriesPreview
		if strings.Contains(r.form, "match=1") {
			preview = (&store.Store{DB: d}).MergeMatchedPreview
		}
		m, err := preview(t.Context(), f.users[login], row("id"), row("from"), nil)
		if err != nil {
			t.Fatalf("plan: %v", err)
		}
		out["plan"] = m.Plan()
	}
	return out
}

// fill puts values into a pattern's path and a form.
func fill(t testing.TB, pattern, form string, v map[string]string) (method, path, body string) {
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
		if _, dup := byPattern[r.pattern]; dup != (r.again != "") {
			t.Errorf("%s: in sweepRoutes again, or says why it's again when it isn't (%q)", r.pattern, r.again)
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
				d, err := exactDigest(t.Context(), a.d)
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
			checkNesting(t, path, w)

			// Each ID swapped for alex's acts like an ID that names nothing.
			_, rawPath, _ := strings.Cut(r.pattern, " ")
			for _, col := range slices.Sorted(maps.Keys(own)) {
				missing := missing
				if m, ok := r.missing[col]; ok {
					missing = m
				} else if rawCols[col] {
					continue
				}
				if slices.Contains(strings.Fields(r.common), col) {
					continue
				}
				if own[col] == theirs[col] {
					t.Fatalf("%s: alex and robin share row %s; select one only alex can reach", col, own[col])
				}
				// try returns the answer, and the digest (or the exact one)
				// of what it left.
				try := func(val string, exact bool) (*httptest.ResponseRecorder, map[string]string) {
					v := maps.Clone(own)
					v[col] = val
					m, p, b := fill(t, r.pattern, r.form, v)
					a := f.app(t)
					w := a.do(m, p, b)
					hash := digest
					if exact {
						hash = exactDigest
					}
					d, err := hash(t.Context(), a.d)
					if err != nil {
						t.Fatal(err)
					}
					return w, d
				}
				wt, dt := try(theirs[col], false)
				wm, dm := try(missing, false)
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
				if wm.Code == http.StatusNotFound {
					if _, de := try(missing, true); len(changed(f.digest, de)) > 0 {
						t.Errorf("a missing %s: 404, but changed %v", col, changed(f.digest, de))
					}
				}
				// So does a malformed one.
				if !rawCols[col] {
					wg, dg := try("not-an-id", false)
					if c := changed(dm, dg); wg.Code != wm.Code || len(c) > 0 {
						t.Errorf("a malformed %s: %d, changed %v; a missing one: %d", col, wg.Code, c, wm.Code)
					}
				}
				norm := func(w *httptest.ResponseRecorder, id string) string {
					page := onceRE.ReplaceAllString(w.Body.String(), "") // new on every page
					return strings.ReplaceAll(page+w.Header().Get("Location"), id, "ID")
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
	var updated bool
	if err := d.QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM change_log WHERE id > ? AND op = 'update')`, since).Scan(&updated); err != nil {
		t.Fatal(err)
	}
	if !updated {
		return nil
	}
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
	if err := entries.Err(); err != nil {
		t.Fatal(err)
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
