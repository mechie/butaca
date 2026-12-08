package web

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/store"
	"github.com/ncruces/go-sqlite3"
	"github.com/ncruces/go-sqlite3/driver"
)

// growBy is how many entries TestPagesDontScaleWithLibrary adds. A page
// that runs a query per row runs at least this many more.
const growBy = 60

// TestPagesDontScaleWithLibrary counts the SQL statements each page runs
// on the demo library, then again after growBy more entries (with passes,
// companions, tags, activity, half on the backlog), and fails on any page
// whose count grew by more than two (room for a section that appears
// once there is data): that's a query per row, which a real library,
// larger than the demo's, would feel on every visit. Counting statements,
// unlike timing, doesn't flake.
func TestPagesDontScaleWithLibrary(t *testing.T) {
	t.Parallel()
	if testing.Short() {
		t.Skip("seeds the demo library")
	}
	ctx := t.Context()
	f := loadSweepFixture(t)
	var statements atomic.Int64
	path := filepath.Join(t.TempDir(), "butaca.db")
	b, err := os.ReadFile(f.golden)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// The app's own connection settings, plus a statement counter.
	d, err := driver.Open("file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)&_txlock=immediate",
		func(c *sqlite3.Conn) error {
			return c.Trace(sqlite3.TRACE_STMT, func(sqlite3.TraceEvent, any, any) error {
				statements.Add(1)
				return nil
			})
		})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	st := &store.Store{DB: d}
	h := New(fullConfig(t, d, f.ids, f.coversDir))

	// Every GET route the sweep knows, called as it calls them.
	type page struct{ name, path string }
	var pages []page
	for _, r := range sweepRoutes {
		if !strings.HasPrefix(r.pattern, "GET ") || r.want != 0 || r.pattern == "GET /covers/{name}" || r.pattern == "GET /photos/{name}" {
			continue
		}
		_, p, q := fill(t, r.pattern, r.form, f.values(t, d, r, alex))
		if q != "" {
			p += "?" + q
		}
		pages = append(pages, page{r.pattern, p})
	}
	count := func() map[string]int64 {
		out := map[string]int64{}
		for _, p := range pages {
			r := httptest.NewRequest(http.MethodGet, "https://butaca.example.ts.net"+p.path, nil)
			r.Header.Set(loginHeader, alex)
			w := httptest.NewRecorder()
			statements.Store(0)
			h.ServeHTTP(w, r)
			if w.Code >= http.StatusBadRequest {
				t.Fatalf("GET %s: %d", p.path, w.Code)
			}
			out[p.name] = statements.Load()
		}
		return out
	}
	before := count()
	grow(t, ctx, st, f.users[alex])
	after := count()
	for _, p := range pages {
		if after[p.name] > before[p.name]+2 {
			t.Errorf("%s: %d statements with %d more entries, %d before", p.name, after[p.name], growBy, before[p.name])
		}
	}
}

// grow adds growBy entries to the user's library, each with what pages
// list per entry.
func grow(t *testing.T, ctx context.Context, st *store.Store, userID int64) {
	t.Helper()
	types := []string{"movie", "book", "game", "show", "comic", "podcast", "board_game"}
	year := fuzzy.Date(fmt.Sprint(testNow().Year()))
	for i := range growBy {
		typ := types[i%len(types)]
		id, err := st.AddEntry(ctx, userID, store.NewEntry{Type: typ, Title: fmt.Sprintf("Bulk %03d", i), Backlog: i%2 == 0})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddPass(ctx, userID, id, store.PassInput{Status: "done", Started: year, Finished: year, Score: i%10 + 1,
			Companions: []string{fmt.Sprintf("Bulk Friend %d", i%7)}}); err != nil {
			t.Fatal(err)
		}
		if err := st.AddTag(ctx, userID, id, fmt.Sprintf("bulk%d", i%5)); err != nil {
			t.Fatal(err)
		}
		if err := st.AddActivity(ctx, userID, id, year, "Bulk", false); err != nil {
			t.Fatal(err)
		}
		if err := st.AddRecommendation(ctx, userID, id, "Bulk Friend 1", "", "", year); err != nil {
			t.Fatal(err)
		}
	}
}
