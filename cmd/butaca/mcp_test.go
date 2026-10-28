package main

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mechie/butaca/internal/db"
)

func TestMcpCmd(t *testing.T) {
	dataDir, _ := testEnv(t)
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	mcp := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		err := mcpCmd(t.Context(), cfg, log, args, strings.NewReader(stdin), &out, io.Discard)
		return out.String(), err
	}
	if _, err := mcp(""); err == nil || !strings.Contains(err.Error(), "no users") {
		t.Errorf("no users: %v", err)
	}

	d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com');
		INSERT INTO works (id, type, title) VALUES (1, 'book', 'The Long Orbit');
		INSERT INTO library_entries (user_id, work_id) VALUES (1, 1);`)
	if err != nil {
		t.Fatal(err)
	}
	session := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}
{"jsonrpc":"2.0","method":"notifications/initialized"}
{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"search_library","arguments":{}}}
`
	out, err := mcp(session)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if err != nil || len(lines) != 2 || !strings.Contains(lines[0], `"protocolVersion":"2025-11-25"`) ||
		!strings.Contains(lines[1], `The Long Orbit`) {
		t.Errorf("session: %v\n%s", err, out)
	}

	_, err = d.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (2, 'Robin', 'robin@example.com')`)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mcp(session); err == nil || !strings.Contains(err.Error(), "-login") {
		t.Errorf("two users, no login: %v", err)
	}
	if out, err := mcp(session, "-login", "robin@example.com"); err != nil || strings.Contains(out, "The Long Orbit") || !strings.Contains(out, "No entries match.") {
		t.Errorf("as Robin: %v\n%s", err, out)
	}
	if _, err := mcp(session, "-db", filepath.Join(t.TempDir(), "missing.db")); err == nil {
		t.Error("a missing database was opened")
	}
}
