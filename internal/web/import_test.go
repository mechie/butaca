package web

import (
	"bytes"
	"encoding/base64"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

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
	if got := importCounts(i18n.For("ca"), rep); got != "3 títols, 2 persones i 1 etiqueta" {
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
	if w := alex.as(robin).sendExport(file); w.Code != http.StatusSeeOther {
		t.Fatalf("import: %d %s", w.Code, pageMessage(w.Body.String()))
	}
	var queued int
	d.QueryRowContext(t.Context(), `SELECT count(*) FROM jobs WHERE kind = ?`, match.Kind).Scan(&queued)
	if queued != 1 {
		t.Errorf("%d matches queued", queued)
	}
}
