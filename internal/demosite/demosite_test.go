package demosite

import (
	"bytes"
	"context"
	"database/sql"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

var snapshot = sync.OnceValues(func() ([]byte, error) {
	dir, err := os.MkdirTemp("", "demosite")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "demo.db")
	if _, err := Build(context.Background(), path, "", time.Now()); err != nil {
		return nil, err
	}
	return os.ReadFile(path)
})

func open(t *testing.T) *Server {
	t.Helper()
	b, err := snapshot()
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), b, Config{Version: "test", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func anyEntry(t *testing.T, s *Server) string {
	t.Helper()
	var id int64
	if err := s.DB.QueryRowContext(t.Context(),
		`SELECT id FROM library_entries WHERE deleted_at IS NULL ORDER BY id LIMIT 1`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return "/entries/" + s.IDs.Encode(id)
}

func do(t *testing.T, s *Server, method, target, form, mode string) (*http.Response, string) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(form))
	if form != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	res := s.Do(r, mode, "")
	b, _ := io.ReadAll(res.Body)
	return res, string(b)
}

// The worker passes the page's whole URL, so a form posted from the site
// itself passes the app's cross-origin protection and one from elsewhere
// doesn't.
func TestCrossOrigin(t *testing.T) {
	s := open(t)
	target := "https://demo.example" + anyEntry(t, s) + "/still"
	for origin, want := range map[string]int{"https://demo.example": http.StatusSeeOther, "https://elsewhere.example": http.StatusForbidden} {
		r := httptest.NewRequest("POST", target, nil)
		r.Header.Set("Origin", origin)
		if got := s.Do(r, "navigate", "").StatusCode; got != want {
			t.Errorf("POST from %s: %d, want %d", origin, got, want)
		}
	}
}

// The site opens its database itself, so its searches need the app's SQL
// functions there too.
func TestSearch(t *testing.T) {
	s := open(t)
	for target, want := range map[string]string{
		"/library?q=guardia+far": "The Lighthouse Keeper", "/people?q=zoe": "Zoë", "/collections?q=sunday+rainy": "Rainy Sunday",
	} {
		if res, body := do(t, s, "GET", target, "", "navigate"); res.StatusCode != http.StatusOK || !strings.Contains(body, want) {
			t.Errorf("%s: %d, want %q in the page", target, res.StatusCode, want)
		}
	}
}

func TestBuild(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo.db")
	covers := filepath.Join(t.TempDir(), "covers")
	v, err := Build(t.Context(), path, covers, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if v == 0 {
		t.Error("schema version 0")
	}
	if _, err := os.Stat(path + "-wal"); err == nil {
		t.Error("a -wal file is left beside the snapshot")
	}
	if files, _ := os.ReadDir(covers); len(files) == 0 {
		t.Error("no covers written")
	}
}

// A library saved from one build finds its covers on the next.
func TestBuildNamesCoversAlike(t *testing.T) {
	names := func() []string {
		dir := t.TempDir()
		if _, err := Build(t.Context(), filepath.Join(dir, "demo.db"), filepath.Join(dir, "covers"), time.Now()); err != nil {
			t.Fatal(err)
		}
		files, err := os.ReadDir(filepath.Join(dir, "covers"))
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, f := range files {
			names = append(names, f.Name())
		}
		d, err := sql.Open("sqlite3", "file:"+filepath.Join(dir, "demo.db")+"?mode=ro")
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		var missing int
		if err := d.QueryRow(`SELECT count(*) FROM (SELECT cover_path p FROM works UNION ALL SELECT photo_path FROM people) WHERE p IS NOT NULL AND p NOT IN (SELECT value FROM json_each(?))`,
			"[\""+strings.Join(names, "\",\"")+"\"]").Scan(&missing); err != nil {
			t.Fatal(err)
		}
		if missing > 0 {
			t.Errorf("%d covers or photos named in the library aren't in the folder", missing)
		}
		return names
	}
	if a, b := names(), names(); !slices.Equal(a, b) {
		t.Errorf("two builds name their covers differently:\n%v\n%v", a, b)
	}
}

// The toast travels in a cookie the worker can't keep, so Do keeps it:
// a fetch doesn't take it, the next page does, once.
func TestToastCrossesRequests(t *testing.T) {
	s := open(t)
	res, _ := do(t, s, "POST", anyEntry(t, s)+"/still", "", "navigate")
	if res.StatusCode != http.StatusSeeOther {
		t.Fatalf("still: %d", res.StatusCode)
	}
	if res.Header.Get("Set-Cookie") != "" {
		t.Error("Set-Cookie reached the worker")
	}
	const shown = `data-hook="toast"`
	if _, body := do(t, s, "GET", "/", "", "cors"); strings.Contains(body, shown) {
		t.Error("a fetch took the toast")
	}
	if _, body := do(t, s, "GET", "/", "", "navigate"); !strings.Contains(body, shown) {
		t.Error("the page after still has no toast")
	}
	if _, body := do(t, s, "GET", "/", "", "navigate"); strings.Contains(body, shown) {
		t.Error("the toast showed twice")
	}
}

func TestDoPassesCookiesAndMode(t *testing.T) {
	var got []string
	app := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Cookie")+"|"+r.Header.Get("Sec-Fetch-Mode")+"|"+r.Header.Get("Tailscale-User-Login"))
		if r.URL.Path == "/set" {
			http.SetCookie(w, &http.Cookie{Name: "kept", Value: "1", Path: "/", Secure: true, HttpOnly: true})
			http.SetCookie(w, &http.Cookie{Name: "tz", Value: "Stale", Path: "/"})
		}
	})
	s := newServer(nil, nil, "", app)
	s.Do(httptest.NewRequest("GET", "/set", nil), "navigate", "")
	r := httptest.NewRequest("GET", "/next", nil)
	r.Header.Set("Cookie", "forged=1")
	s.Do(r, "cors", "Europe%2FMadrid")
	want := []string{"|navigate|" + Login, "kept=1; tz=Europe%2FMadrid|cors|" + Login}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("requests:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The worker hands the page the body as Do returns it, and a Response a
// worker makes isn't decoded: whatever the browser would accept, nothing
// comes back compressed.
func TestDoServesUncompressed(t *testing.T) {
	s := open(t)
	for _, path := range []string{"/static/app.css", "/library"} {
		r := httptest.NewRequest("GET", path, nil)
		r.Header.Set("Accept-Encoding", "gzip")
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		res := s.Do(r, "navigate", "")
		b, _ := io.ReadAll(res.Body)
		if enc := res.Header.Get("Content-Encoding"); enc != "" || res.StatusCode != http.StatusOK || !bytes.Contains(b, []byte("{")) && !bytes.Contains(b, []byte("<")) {
			t.Errorf("%s: %d, Content-Encoding %q, body %.40q", path, res.StatusCode, enc, b)
		}
	}
}

func TestSerializeKeepsEdits(t *testing.T) {
	s := open(t)
	entry := anyEntry(t, s)
	if res, _ := do(t, s, "POST", entry+"/tags", "tag=kept-in-the-browser", "navigate"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("tag: %d", res.StatusCode)
	}
	b, err := s.Serialize(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	again, err := Open(t.Context(), b, Config{Version: "test", Log: slog.New(slog.DiscardHandler)})
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if _, body := do(t, again, "GET", entry, "", "navigate"); !strings.Contains(body, "kept-in-the-browser") {
		t.Error("the tag is gone after Serialize and Open")
	}
}

// An edit changes the opened library, not the snapshot it was opened from.
func TestOpenCopiesTheSnapshot(t *testing.T) {
	b, err := snapshot()
	if err != nil {
		t.Fatal(err)
	}
	before := bytes.Clone(b)
	s := open(t)
	if res, _ := do(t, s, "POST", anyEntry(t, s)+"/tags", "tag=only-in-memory", "navigate"); res.StatusCode != http.StatusSeeOther {
		t.Fatalf("tag: %d", res.StatusCode)
	}
	if !bytes.Equal(b, before) {
		t.Error("an edit wrote into the snapshot")
	}
}

// With providers, a demo book can be refreshed from Open Library (its ID
// is out of the real ones' range: it fails rather than finds another
// book), and covers come from the covers folder. Nothing here reaches a
// provider.
func TestProvidersAndCovers(t *testing.T) {
	dir := t.TempDir()
	path, coversDir := filepath.Join(dir, "demo.db"), filepath.Join(dir, "covers")
	if _, err := Build(t.Context(), path, coversDir, time.Now()); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	s, err := Open(t.Context(), b, Config{Version: "test", Log: slog.New(slog.DiscardHandler), Providers: true, CoversDir: coversDir})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	var book int64
	var cover string
	if err := s.DB.QueryRowContext(t.Context(), `
		SELECT e.id, w.cover_path FROM library_entries e JOIN works w ON w.id = e.work_id
		WHERE w.external_ids ->> 'openlibrary' IS NOT NULL AND w.cover_path IS NOT NULL LIMIT 1`).Scan(&book, &cover); err != nil {
		t.Fatal(err)
	}
	entry := "/entries/" + s.IDs.Encode(book)
	if _, body := do(t, s, "GET", entry, "", "navigate"); !strings.Contains(body, `action="`+entry+`/refresh"`) {
		t.Error("a demo book offers no refresh from Open Library")
	}
	if res, _ := do(t, s, "GET", "/covers/"+cover, "", "no-cors"); res.StatusCode != http.StatusOK {
		t.Errorf("cover %s: %d", cover, res.StatusCode)
	}
}
