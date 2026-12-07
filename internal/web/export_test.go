package web

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"strings"
	"testing"
)

func TestExport(t *testing.T) {
	t.Parallel()
	c := newClient(t)
	contains(t, "settings", c.get("/settings"), `href="/export/json"`, `href="/export/csv"`)

	entry := c.post("/add", form("type", "book", "title", "The Long Orbit", "then", "none"))
	c.post(entry+"/log", form("status", "done", "finished_y", "2025", "score", "8", "companions", "Sam"))
	gone := c.post("/add", form("type", "movie", "title", "Northbound", "then", "none"))
	c.post(gone+"/delete", form())
	robin := c.as("robin@example.com")
	robin.post("/add", form("type", "game", "title", "Robin's Quest", "then", "none"))

	download := func(c *client, path, wantType, wantName string) []byte {
		t.Helper()
		w := c.req(http.MethodGet, path, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
		h := w.Header()
		if h.Get("Content-Type") != wantType || h.Get("Cache-Control") != "no-store" {
			t.Errorf("%s: headers %v", path, h)
		}
		disp, params, err := mime.ParseMediaType(h.Get("Content-Disposition"))
		if err != nil || disp != "attachment" || params["filename"] != wantName {
			t.Errorf("%s: Content-Disposition %q", path, h.Get("Content-Disposition"))
		}
		return w.Body.Bytes()
	}

	body := download(c, "/export/json", "application/json", "butaca-export-2026-10-24.json")
	var doc struct {
		Version int                         `json:"version"`
		Tables  map[string][]map[string]any `json:"tables"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		t.Fatal(err)
	}
	s := string(body)
	contains(t, "alex's export", s, "The Long Orbit", "Northbound", "Sam", `"deleted_at": "20`)
	lacks(t, "alex's export", s, "Robin's Quest", "robin@example.com")
	if doc.Version != 1 || len(doc.Tables["library_entries"]) != 2 || len(doc.Tables["passes"]) != 1 {
		t.Errorf("export %s", s)
	}

	// The file is named for the user's date: already the 25th in Kiribati.
	c.tz = "Pacific/Kiritimati"
	body = download(c, "/export/csv", "application/zip", "butaca-export-2026-10-25.zip")
	zr, err := zip.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, f := range zr.File {
		rc, _ := f.Open()
		io.Copy(&all, rc)
		rc.Close()
	}
	contains(t, "alex's CSV export", all.String(), "The Long Orbit", "Northbound")
	lacks(t, "alex's CSV export", all.String(), "Robin's Quest")

	lacks(t, "robin's export", string(download(robin, "/export/json", "application/json", "butaca-export-2026-10-24.json")),
		"The Long Orbit", "Sam", "alex@example.com")

	if w := c.req(http.MethodGet, "/export/xml", nil); w.Code != http.StatusNotFound {
		t.Errorf("unknown format: %d", w.Code)
	}
}
