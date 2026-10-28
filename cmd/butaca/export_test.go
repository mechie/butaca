package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db"
)

func TestExportCmd(t *testing.T) {
	dataDir, _ := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.ExecContext(t.Context(), `
		INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com'), (2, 'Robin', 'robin@example.com');
		INSERT INTO works (id, type, title) VALUES (1, 'book', 'The Long Orbit'), (2, 'movie', 'Northbound');
		INSERT INTO library_entries (user_id, work_id) VALUES (1, 1), (2, 2);
		INSERT INTO library_entries (user_id, work_id, deleted_at) VALUES (1, 2, '2026-10-01T00:00:00Z');`)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}

	// JSON to stdout.
	code, out, errOut := runCmd(t, "export", "-login", "alex@example.com")
	var doc struct {
		Format string                      `json:"format"`
		UserID int64                       `json:"user_id"`
		Tables map[string][]map[string]any `json:"tables"`
	}
	if code != 0 || json.Unmarshal([]byte(out), &doc) != nil {
		t.Fatalf("export: %d %q %q", code, out, errOut)
	}
	if doc.Format != "butaca-export" || doc.UserID != 1 || len(doc.Tables["library_entries"]) != 2 || len(doc.Tables["works"]) != 2 {
		t.Errorf("export: %+v", doc)
	}
	if doc.Tables["library_entries"][1]["deleted_at"] != "2026-10-01T00:00:00Z" {
		t.Errorf("trashed entry %v", doc.Tables["library_entries"][1])
	}

	// CSV into a file.
	zipPath := filepath.Join(t.TempDir(), "out.zip")
	code, out, errOut = runCmd(t, "export", "-login", "robin@example.com", "-format", "csv", "-o", zipPath)
	if code != 0 || strings.TrimSpace(out) != zipPath {
		t.Fatalf("export csv: %d %q %q", code, out, errOut)
	}
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	found := map[string]bool{}
	for _, f := range zr.File {
		found[f.Name] = true
		if f.Name == "works.csv" {
			rc, _ := f.Open()
			var b bytes.Buffer
			b.ReadFrom(rc)
			rc.Close()
			if !strings.Contains(b.String(), "Northbound") || strings.Contains(b.String(), "The Long Orbit") {
				t.Errorf("robin's works.csv:\n%s", b.String())
			}
		}
	}
	if !found["manifest.json"] || !found["library_entries.csv"] {
		t.Errorf("zip holds %v", found)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(zipPath), ".butaca-export-*")); len(left) != 0 {
		t.Errorf("temp files left: %v", left)
	}

	// Mistakes.
	if code, _, errOut := runCmd(t, "export", "-login", "nobody@example.com"); code != 1 || !strings.Contains(errOut, "no user") {
		t.Errorf("unknown login: %d %q", code, errOut)
	}
	for _, args := range [][]string{{}, {"-login", "alex@example.com", "-format", "xml"}, {"-login", "alex@example.com", "extra"}} {
		if code, _, _ := runCmd(t, append([]string{"export"}, args...)...); code != 2 {
			t.Errorf("export %v: %d", args, code)
		}
	}
	bad := filepath.Join(t.TempDir(), "nope.json")
	if code, _, _ := runCmd(t, "export", "-login", "alex@example.com", "-db", filepath.Join(t.TempDir(), "missing.db"), "-o", bad); code != 1 {
		t.Errorf("missing database: %d", code)
	}
	if _, err := os.Stat(bad); err == nil {
		t.Error("output written for a failed export")
	}
}
