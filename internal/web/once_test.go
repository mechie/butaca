package web

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/store"
)

var (
	onceRE    = regexp.MustCompile(`<input type="hidden" name="once" value="([A-Z2-7]+)" autocomplete="off">`)
	formTagRE = regexp.MustCompile(`(?s)<form ([^>]*)>(.*?)</form>`)
	actionRE  = regexp.MustCompile(`action="([^"]*)"`)
)

// replaced are routes that write again when they're sent again, and
// leave the library as the first time did.
var replaced = map[string]string{
	"POST /health/dismiss": "the dismissal takes the place of the one before",
}

// firstKnows are routes that change nothing more when they're sent again,
// but whose first answer says something the second can't tell.
var firstKnows = map[string]string{
	"POST /settings/stores/{service}/disconnect": "whether the store ended the sign-in, which is gone by the second",
}

// TestSentAgain sends each route's form (sweepRoutes) twice. Where the
// second changes something, or can't tell what the first did, every form
// that posts there has a key, and with it the second changes nothing and
// leads where the first did.
func TestSentAgain(t *testing.T) {
	t.Parallel()
	f := loadSweepFixture(t)
	read := f.app(t)
	var mu sync.Mutex
	adds := map[string]bool{} // the routes that save something more, or in firstKnows
	for pattern := range firstKnows {
		adds[pattern] = true
	}
	t.Run("routes", func(t *testing.T) {
		for _, r := range sweepRoutes {
			if !strings.HasPrefix(r.pattern, "POST ") || replaced[r.pattern] != "" {
				continue
			}
			t.Run(r.pattern, func(t *testing.T) {
				t.Parallel()
				method, path, body := fill(t, r.pattern, r.form, f.values(t, read.d, r, sweepAttacker))
				// twice says whether the second of two changes anything.
				twice := func(body string) (first, second *httptest.ResponseRecorder, more []string) {
					a := f.app(t)
					first = a.do(method, path, body)
					// What's skipped as of now writes again only in a later second.
					for _, table := range []string{"library_entries", "series_follows"} {
						if _, err := a.d.ExecContext(t.Context(), `UPDATE `+table+` SET news_seen_at = '2026-10-24T11:00:00Z' WHERE news_seen_at IS NOT NULL`); err != nil {
							t.Fatal(err)
						}
					}
					before := rowCounts(t, a.d)
					second = a.do(method, path, body)
					return first, second, changed(before, rowCounts(t, a.d))
				}
				if _, _, more := twice(body); len(more) == 0 {
					return
				}
				mu.Lock()
				adds[r.pattern] = true
				mu.Unlock()
				first, second, more := twice(strings.TrimPrefix(body+"&once=K", "&"))
				if len(more) > 0 {
					t.Errorf("sent again with its key, it changed %v", more)
				}
				if to := first.Header().Get("Location"); second.Code != first.Code || second.Header().Get("Location") != to {
					t.Errorf("the first led to %d %s, the second to %d %s", first.Code, to, second.Code, second.Header().Get("Location"))
				}
			})
		}
	})

	// Every form on a page (or that comes back refused) that posts to one
	// of those has a key.
	mux := http.NewServeMux()
	(&server{}).routes(mux)
	seen := map[string]bool{}
	check := func(from, page string) {
		t.Helper()
		for _, m := range formTagRE.FindAllStringSubmatch(page, -1) {
			action := actionRE.FindStringSubmatch(m[1])
			if action == nil || !strings.Contains(m[1], `method="post"`) {
				continue
			}
			_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, action[1], nil))
			keys := len(onceRE.FindAllString(m[2], -1))
			if !adds[pattern] {
				if keys > 0 {
					t.Errorf("%s: the form that posts to %s has a key, and saves the same sent twice without one", from, action[1])
				}
				continue
			}
			seen[pattern] = true
			if keys != 1 {
				t.Errorf("%s: the form that posts to %s, sent twice, saves twice: it needs {{template \"once\"}}", from, action[1])
			}
			// What a key's form says is compared without its files.
			if strings.Contains(m[1], "enctype") {
				t.Errorf("%s: the form that posts to %s has a key, and may have a file", from, action[1])
			}
		}
	}
	for _, r := range sweepRoutes {
		if r.pattern == "/" || strings.HasSuffix(r.pattern, "/wrapped.zip") { // the pictures take long to draw
			continue
		}
		values := f.values(t, read.d, r, sweepAttacker)
		if method, path, body := fill(t, r.pattern, r.form, values); method == http.MethodGet {
			check(r.pattern, read.do(method, path, body).Body.String())
		} else if r.invalid != "" {
			_, _, body = fill(t, r.pattern, strings.ReplaceAll(r.invalid, "{long}", strings.Repeat("a", store.MaxNotes+1)), values)
			check(r.pattern+", refused", read.do(method, path, body).Body.String())
		}
	}
	for _, filter := range inboxFilters {
		check("the inbox's "+filter, read.do(http.MethodGet, "/inbox", "show="+filter).Body.String())
	}
	for query, page := range map[string]string{
		// One of each kind: its forms are the same on the others.
		`SELECT min(e.id) FROM library_entries e JOIN works w ON w.id = e.work_id WHERE e.user_id = ? AND e.deleted_at IS NULL GROUP BY w.type, w.is_custom`: "/entries/%",
		`SELECT id FROM collections WHERE user_id = ? AND deleted_at IS NULL`:                                                                                "/collections/%?edit=1",
	} {
		rows, err := read.d.QueryContext(t.Context(), query, f.users[sweepAttacker])
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			var id int64
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			path, params, _ := strings.Cut(strings.ReplaceAll(page, "%", f.ids.Encode(id)), "?")
			check(path, read.do(http.MethodGet, path, params).Body.String())
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	for pattern := range adds {
		if !seen[pattern] {
			t.Errorf("no page has a form that posts to %s", pattern)
		}
	}
}

// rowCounts is how many rows each table has: change_log gains one for
// each change to the user's rows.
func rowCounts(t *testing.T, d *sql.DB) map[string]string {
	t.Helper()
	var all string
	if err := d.QueryRowContext(t.Context(), `SELECT group_concat('SELECT ''' || name || ''', count(*) FROM "' || name || '"', ' UNION ALL ')
		FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%'`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	rows, err := d.QueryContext(t.Context(), all)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var table, n string
		if err := rows.Scan(&table, &n); err != nil {
			t.Fatal(err)
		}
		out[table] = n
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// key is the key of the form on a page that posts to action.
func (c *client) key(page, action string) string {
	c.t.Helper()
	for _, m := range formTagRE.FindAllStringSubmatch(c.get(page), -1) {
		if a := actionRE.FindStringSubmatch(m[1]); a != nil && a[1] == action {
			if k := onceRE.FindStringSubmatch(m[2]); k != nil {
				return k[1]
			}
		}
	}
	c.t.Fatalf("%s: no form with a key posts to %s", page, action)
	return ""
}

// A form sent again is answered as the first time, toast included, and
// saves nothing; one from a page drawn since is a play of its own,
// though it says the same.
func TestOnce(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	e := c.post("/add", form("type", "board_game", "title", "Lighthouse Keepers", "then", "none"))
	plays := func() int { return strings.Count(c.get(e+"?plays=all"), `data-hook="play"`) }
	key := c.key(e, e+"/plays")
	play := func(kv ...string) *httptest.ResponseRecorder {
		return c.req(http.MethodPost, e+"/plays", form(append([]string{"outcome", "competitive"}, kv...)...))
	}

	// Refused, it saves nothing, so it can be sent again corrected.
	if w := play("date", "2026-13-01", "once", key); w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a month 13: %d", w.Code)
	}
	first := play("date", "2026-10-01", "once", key)
	again := play("date", "2026-10-01", "once", key)
	if n := plays(); n != 1 {
		t.Errorf("%d plays after sending one twice", n)
	}
	if v := toastValues(t, first); v.Get("m") != "toast.played" || v.Get("f") == "" || toastValues(t, again).Encode() != v.Encode() {
		t.Errorf("toasts %v, then %v", v, toastValues(t, again))
	}
	// app.js's own request is answered in its own way.
	r := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+e+"/plays",
		strings.NewReader(form("outcome", "competitive", "date", "2026-10-01", "once", key).Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.Header.Set(loginHeader, c.login)
	r.Header.Set(goHeader, "1")
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	if w.Code != http.StatusNoContent || w.Header().Get(goHeader) != e {
		t.Errorf("sent again by app.js: %d %q", w.Code, w.Header().Get(goHeader))
	}

	// Nor is it another one when the list around it has grown.
	if v := toastValues(t, play("date", "2026-10-01", "once", key, "n", "100")); v.Get("m") != "toast.played" {
		t.Errorf("sent again from a list that has grown: toast %v", v)
	}

	// Changed since, it isn't saved either, and says so.
	other := play("date", "2026-10-02", "once", key)
	if v := toastValues(t, other); v.Get("m") != "toast.saved_before" || v.Get("f") != "" || other.Header().Get("Location") != e {
		t.Errorf("changed and sent again: %q, toast %v", other.Header().Get("Location"), v)
	}
	if n := plays(); n != 1 {
		t.Errorf("%d plays after sending it again, changed", n)
	}

	// Another page's form, another form with that key and one without any.
	play("date", "2026-10-01", "once", c.key(e, e+"/plays"))
	play("date", "2026-10-01")
	play("date", "2026-10-01")
	if n := plays(); n != 4 {
		t.Errorf("%d plays, want 4", n)
	}
	c.post(e+"/activity", form("date_y", "2025", "note", "Again", "once", key))
	contains(t, "the entry", c.get(e), "Again")
	// Someone else's form with that key is theirs.
	theirs := c.as(sweepAttacker).post("/people", form("name", "Quinn", "once", key))
	if mine := c.post("/people", form("name", "Quinn", "once", key)); mine == theirs {
		t.Errorf("both led to %s", mine)
	}
}

// A form is locked while it's being saved, so that another like it waits
// for its answer, and is saved once. A browser that goes away doesn't
// stop a save halfway.
func TestOnceLocked(t *testing.T) {
	t.Parallel()
	s := &server{Config: Config{Now: testNow}}
	gone, cancel := context.WithCancel(t.Context())
	cancel()
	saved := 0
	save := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		saved++
		if err := r.Context().Err(); err != nil {
			t.Errorf("saving: %v", err)
		}
		if len(s.sent.kept) != 1 {
			t.Errorf("%d forms remembered while saving one", len(s.sent.kept))
		}
		for _, f := range s.sent.kept {
			if f.TryLock() {
				f.Unlock()
				t.Error("another like it wouldn't wait")
			}
		}
		seeOther(w, r, "/done")
	})
	for range 2 {
		r := httptest.NewRequest(http.MethodPost, "/", nil).WithContext(gone)
		r.PostForm = url.Values{"once": {"K"}}
		w := httptest.NewRecorder()
		s.once(w, r, save)
		if to := w.Header().Get("Location"); to != "/done" {
			t.Errorf("led to %q", to)
		}
	}
	if saved != 1 {
		t.Errorf("saved %d times", saved)
	}
	for _, f := range s.sent.kept {
		if !f.TryLock() {
			t.Error("it's still locked once it's answered")
		}
	}
}

// A form is remembered for at least a day since it was last sent, as it
// may only have been saved then, and not for ever.
func TestOnceForms(t *testing.T) {
	t.Parallel()
	var o onceForms
	of := func(key byte, d time.Duration) *onceForm {
		return o.of(onceKey{key}, func() time.Time { return testNow().Add(d) })
	}
	a, b := of(1, 0), of(2, onceKept)
	if a == b || of(1, onceKept) != a {
		t.Error("a form isn't itself, or is another")
	}
	// A second day starts, and a third.
	if of(2, onceKept+1) != b || len(o.kept) != 1 || len(o.before) != 2 {
		t.Errorf("%d forms of the second day and %d before, want 1 and 2", len(o.kept), len(o.before))
	}
	if of(3, 2*onceKept+2); of(2, 2*onceKept+2) != b {
		t.Error("a form sent again is forgotten within a day of that")
	}
	if of(1, 2*onceKept+2) == a {
		t.Error("a form is remembered for more than two days")
	}
	// Two days without any forget them all, and no less does.
	third := 2*onceKept + 2
	if of(2, third+2*onceKept) != b {
		t.Error("a form is forgotten after two days without any")
	}
	if of(2, third+4*onceKept+1) == b || len(o.before) != 0 {
		t.Errorf("%d forms remembered after more than two days without any", len(o.before))
	}
}

// What a shared link's form is refused for saves nothing, as the form
// that comes back is sent again.
func TestAddRefusedRecommender(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	names := "Alex"
	for i := range store.MaxPeople {
		names += fmt.Sprintf(", Sam %d", i)
	}
	w := c.req(http.MethodPost, "/add", form("type", "movie", "title", "Northbound", "then", "backlog",
		"shared", "https://example.com/northbound", "people", names))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("too many recommenders: %d", w.Code)
	}
	contains(t, "the form again", w.Body.String(), `value="Northbound"`, `<label class="invalid">People`, names)
	lacks(t, "the library", c.get("/library"), "Northbound")
}
