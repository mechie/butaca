package web

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/export"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/match"
	"github.com/mechie/butaca/internal/store"
)

// sendExport posts file to the import page as the form would, or the
// form without a file if file is nil.
func (c *client) sendExport(file []byte) *httptest.ResponseRecorder {
	c.t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if file != nil {
		fw, err := mw.CreateFormFile("file", "butaca-export.json")
		if err != nil {
			c.t.Fatal(err)
		}
		fw.Write(file)
	}
	mw.Close()
	r := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+importPath, &body)
	r.Header.Set(loginHeader, c.login)
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	if c.lang != "" {
		r.Header.Set("Accept-Language", c.lang)
	}
	r.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	c.h.ServeHTTP(w, r)
	return w
}

// An export too large to keep in memory is on disk while it's imported.
func TestImportLargeFile(t *testing.T) {
	t.Parallel()
	alex := newClient(t)
	alex.post("/add", form("type", "live_event", "title", "Moonlight Fair", "then", "none"))
	file := alex.req(http.MethodGet, "/export/json", nil).Body.Bytes()
	file = append(file, bytes.Repeat([]byte(" "), 5<<20)...)
	robin := alex.as(robin)
	if w := robin.sendExport(file); w.Code != http.StatusSeeOther {
		t.Fatalf("import: %d %s", w.Code, pageMessage(w.Body.String()))
	}
	if page := robin.get("/library"); !strings.Contains(page, "Moonlight Fair") {
		t.Error("nothing was imported")
	}
}

func TestImportPage(t *testing.T) {
	t.Parallel()
	alex := newClient(t)
	robin := alex.as(robin)
	alex.post("/add", form("type", "live_event", "title", "Moonlight Fair", "then", "none"))
	w := alex.req(http.MethodGet, "/export/json", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("export: %d", w.Code)
	}
	file := w.Body.Bytes()

	// Home offers the import to a brand-new library only.
	if page := robin.get("/"); !strings.Contains(page, `href="/import"`) {
		t.Error("Home doesn't offer an import to a brand-new library")
	}
	if page := alex.get("/"); strings.Contains(page, `href="/import"`) {
		t.Error("Home offers an import to a library that isn't brand-new")
	}
	// Alex's library isn't empty: no form, and a form sent all the same
	// is refused.
	if page := alex.get(importPath); strings.Contains(page, `name="file"`) || !strings.Contains(page, "only be imported into a brand-new library") {
		t.Errorf("a library that isn't empty gets the form:\n%s", pageMessage(page))
	}
	if w := alex.sendExport(file); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), "Something has been added to this library") {
		t.Errorf("import into a library that isn't empty: %d %s", w.Code, pageMessage(w.Body.String()))
	}

	if page := robin.get(importPath); !strings.Contains(page, `name="file"`) || !strings.Contains(page, `enctype="multipart/form-data"`) {
		t.Errorf("an empty library gets no form:\n%s", pageMessage(page))
	}
	for _, c := range []struct {
		file []byte
		want string
	}{
		{nil, "Pick an export file."},
		{[]byte("Moonlight Fair, 2026"), "isn&#39;t a Butaca export"},
		{bytes.Replace(file, []byte(`"version": 1`), []byte(`"version": 9`), 1), "a format this Butaca can"},
	} {
		w := robin.sendExport(c.file)
		if w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), c.want) ||
			!strings.Contains(w.Body.String(), `<label class="invalid">`) {
			t.Errorf("%q: %d %s", c.file, w.Code, pageMessage(w.Body.String()))
		}
	}

	w = robin.sendExport(file)
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("import: %d %s", w.Code, pageMessage(w.Body.String()))
	}
	var said url.Values
	for _, c := range w.Result().Cookies() {
		if c.Name == toastCookie {
			raw, _ := base64.RawURLEncoding.DecodeString(c.Value)
			said, _ = url.ParseQuery(string(raw))
		}
	}
	if said.Get("m") != "toast.imported" || said.Get("t") != "1 title" {
		t.Errorf("toast %v", said)
	}
	if page := robin.get("/library"); !strings.Contains(page, "Moonlight Fair") {
		t.Error("the imported title isn't in robin's library")
	}
	if page := robin.get(importPath); strings.Contains(page, `name="file"`) {
		t.Error("the form shows after importing")
	}
	if page := robin.get("/"); strings.Contains(page, `href="/import"`) {
		t.Error("Home offers an import after importing")
	}
}

func TestImportCounts(t *testing.T) {
	t.Parallel()
	rep := export.Report{Rows: map[string]int{"library_entries": 3, "people": 2, "tags": 1}}
	if got := importCounts(i18n.For("en"), rep); got != "3 titles, 2 people and 1 tag" {
		t.Errorf("en: %q", got)
	}
	if got := importCounts(i18n.For("ca"), rep); got != "3 títols, 2 persones i 1 etiqueta" { // typos:ignore-line (Catalan)
		t.Errorf("ca: %q", got)
	}
	rep.Rows["people"], rep.Rows["tags"] = 0, 0
	if got := importCounts(i18n.For("en"), rep); got != "3 titles" {
		t.Errorf("titles alone: %q", got)
	}
}

// The import form takes a file of export.MaxSize bytes, which a form with
// a cover couldn't, and refuses a larger one by its size.
func TestImportSize(t *testing.T) {
	t.Parallel()
	robin := newClient(t).as(robin)
	for size, want := range map[int]string{export.MaxSize: "isn&#39;t a Butaca export", export.MaxSize + 1: "over 64 MB"} {
		if w := robin.sendExport(make([]byte, size)); w.Code != http.StatusUnprocessableEntity || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%d bytes: %d %s", size, w.Code, pageMessage(w.Body.String()))
		}
	}
	// A file larger than the form may be is stopped as it's read, and
	// gets the page all the same, in the user's language.
	robin.lang = "ca"
	if w := robin.sendExport(make([]byte, maxExportUpload)); w.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(w.Body.String(), "passa de 64 MB") || !strings.Contains(w.Body.String(), `name="file"`) {
		t.Errorf("a file over the form's limit: %d %s", w.Code, pageMessage(w.Body.String()))
	}
}

// The import's POST may take longer to send than the server allows a
// form, and longer to answer.
func TestUploadDeadlines(t *testing.T) {
	t.Parallel()
	for _, extend := range []bool{false, true} {
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if extend {
				uploadDeadlines(w)
			}
			b, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			time.Sleep(300 * time.Millisecond)
			w.Write(b)
		}))
		srv.Config.ReadTimeout = 200 * time.Millisecond
		srv.Config.WriteTimeout = 200 * time.Millisecond
		srv.Start()
		pr, pw := io.Pipe()
		go func() {
			pw.Write([]byte("slow "))
			time.Sleep(300 * time.Millisecond)
			pw.Write([]byte("upload"))
			pw.Close()
		}()
		res, err := http.Post(srv.URL, "text/plain", pr)
		var got []byte
		if err == nil {
			got, err = io.ReadAll(res.Body)
			res.Body.Close()
		}
		if ok := err == nil && string(got) == "slow upload"; ok != extend {
			t.Errorf("extended %t: %q, %v", extend, got, err)
		}
		srv.Close()
	}
}

// Titles the export left waiting for a match are queued to be matched.
func TestImportQueuesMatches(t *testing.T) {
	t.Parallel()
	d := dbtest.Migrated(t)
	st := &store.Store{DB: d}
	m := &match.Matcher{Store: st, Shared: &store.Shared{DB: d}, Queue: &jobs.Queue{DB: d}, Log: slog.New(slog.DiscardHandler)}
	alex := newApp(t, d, func(c *Config) { c.Matcher = m })
	alex.post("/add", form("type", "book", "title", "The Long Orbit", "then", "none"))
	if _, err := d.ExecContext(t.Context(), `INSERT INTO matches (user_id, work_id) SELECT user_id, work_id FROM library_entries`); err != nil {
		t.Fatal(err)
	}
	file := alex.req(http.MethodGet, "/export/json", nil).Body.Bytes()
	var before int
	d.QueryRowContext(t.Context(), `SELECT count(*) FROM jobs`).Scan(&before)
	if before != 0 {
		t.Fatalf("%d jobs before the import", before)
	}
	// All of it or nothing: with no job, no import either.
	exec := func(q string) {
		t.Helper()
		if _, err := d.ExecContext(t.Context(), q); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TRIGGER broken BEFORE INSERT ON jobs BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if w := alex.as(robin).sendExport(file); w.Code != http.StatusInternalServerError {
		t.Errorf("import without its jobs: %d", w.Code)
	}
	exec(`DROP TRIGGER broken`)
	if w := alex.as(robin).sendExport(file); w.Code != http.StatusSeeOther {
		t.Fatalf("import: %d %s", w.Code, pageMessage(w.Body.String()))
	}
	var queued int
	d.QueryRowContext(t.Context(), `SELECT count(*) FROM jobs WHERE kind = ?`, match.Kind).Scan(&queued)
	if queued != 1 {
		t.Errorf("%d matches queued", queued)
	}
}

// A row the server can't add is named in the user's language, not the
// schema's English.
func TestImportRefusedRow(t *testing.T) {
	t.Parallel()
	alex := newClient(t)
	alex.post("/add", form("type", "live_event", "title", "Moonlight Fair", "then", "none"))
	var doc map[string]any
	if err := json.Unmarshal([]byte(alex.get("/export/json")), &doc); err != nil {
		t.Fatal(err)
	}
	entries := doc["tables"].(map[string]any)["library_entries"].([]any)
	entries[0].(map[string]any)["colour"] = "red"
	file, _ := json.Marshal(doc)
	robin := alex.as(robin)
	robin.lang = "ca"
	w := robin.sendExport(file)
	if body := w.Body.String(); w.Code != http.StatusUnprocessableEntity ||
		!strings.Contains(body, "la fila 1 de la taula library_entries") || strings.Contains(body, "colour") {
		t.Errorf("%d %s", w.Code, pageMessage(body))
	}
}

func TestRefusedMessage(t *testing.T) {
	t.Parallel()
	p := i18n.For("en")
	for _, c := range []struct {
		e    export.Error
		want string
	}{
		{export.Error{Code: export.CodeNewer}, "This export comes from a newer Butaca: update this one first."},
		{export.Error{Code: export.CodeInvalid, Table: "passes", Row: 1}, "Row 1 of the passes table can't be added, so nothing was imported."},
		{export.Error{Code: export.CodeInvalid, Table: "works"}, "The works table can't be added, so nothing was imported."},
	} {
		if got := refusedMessage(p, &c.e); got != c.want {
			t.Errorf("%+v: %q", c.e, got)
		}
	}
}

// Only the import page turns a form over its limit into its own page: a
// broken form there, or an image form too large, is a bad request.
func TestImportBadForms(t *testing.T) {
	t.Parallel()
	robin := newClient(t).as(robin)
	send := func(path, body string) int {
		r := httptest.NewRequest(http.MethodPost, "https://butaca.example.ts.net"+path, strings.NewReader(body))
		r.Header.Set(loginHeader, robin.login)
		r.Header.Set("Sec-Fetch-Site", "same-origin")
		r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
		w := httptest.NewRecorder()
		robin.h.ServeHTTP(w, r)
		return w.Code
	}
	if code := send(importPath, "not a form"); code != http.StatusBadRequest {
		t.Errorf("a broken import form: %d", code)
	}
	big := "--x\r\nContent-Disposition: form-data; name=\"file\"; filename=\"a.jpg\"\r\n\r\n" + strings.Repeat("a", maxUpload) + "\r\n--x--\r\n"
	if code := send("/people/new", big); code != http.StatusBadRequest {
		t.Errorf("an image form too large: %d", code)
	}
}
