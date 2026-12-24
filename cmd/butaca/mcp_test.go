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

func TestLoadConfigRemoteMCP(t *testing.T) {
	env := map[string]string{
		"BUTACA_ADDR":     "unix:/run/butaca/butaca.sock",
		"BUTACA_MCP_ADDR": "unix:/run/butaca-mcp/mcp.sock",
		"BUTACA_MCP_URL":  "https://butaca-mcp.example.ts.net",
		"BUTACA_APP_URL":  "https://butaca.example.ts.net",
	}
	get := func(k string) string { return env[k] }
	c, err := loadConfig(get)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.MCPRedirectURIs) != 1 || c.MCPRedirectURIs[0] != "https://claude.ai/api/mcp/auth_callback" {
		t.Errorf("remote MCP config: %+v", c)
	}
	for k, v := range map[string]string{
		"BUTACA_MCP_ADDR": "127.0.0.1:8443", // a port: refused
		"BUTACA_MCP_URL":  "",
		"BUTACA_APP_URL":  "",
	} {
		old := env[k]
		env[k] = v
		if _, err := loadConfig(get); err == nil {
			t.Errorf("%s=%q accepted", k, v)
		}
		env[k] = old
	}
	for _, bad := range []string{env["BUTACA_ADDR"], "unix:/run//butaca/./butaca.sock", "unix:mcp.sock"} {
		env["BUTACA_MCP_ADDR"] = bad
		if _, err := loadConfig(get); err == nil {
			t.Errorf("accepted as the MCP socket: %s", bad)
		}
	}
	// link/.. isn't where it reads, so the paths stay as given.
	env["BUTACA_ADDR"], env["BUTACA_MCP_ADDR"] = "unix:/run/link/../app.sock", "unix:/run/link/../mcp.sock"
	if c, err = loadConfig(get); err != nil || c.Addr != env["BUTACA_ADDR"] || c.MCPAddr != env["BUTACA_MCP_ADDR"] {
		t.Errorf("sockets %s and %s, %v", c.Addr, c.MCPAddr, err)
	}
}

func TestMcpGrantsCmd(t *testing.T) {
	dataDir, _ := testEnv(t)
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewJSONHandler(io.Discard, nil))
	cmd := func(args ...string) (string, error) {
		var out bytes.Buffer
		err := mcpCmd(t.Context(), cfg, log, args, strings.NewReader(""), &out, io.Discard)
		return out.String(), err
	}
	if _, err := cmd("grants"); err == nil {
		t.Error("grants on a missing database")
	}
	if code, _, errOut := runCmd(t, "migrate"); code != 0 {
		t.Fatal(errOut)
	}
	d, err := db.Open(t.Context(), filepath.Join(dataDir, "butaca.db"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = d.Exec(`INSERT INTO users (id, display_name, auth_subject) VALUES (1, 'Alex', 'alex@example.com');
		INSERT INTO oauth_clients (id, name, redirect_uris, created_at) VALUES ('c1', 'Claude', '[]', '2026-10-01T00:00:00Z');
		INSERT INTO oauth_grants (id, user_id, client_id, scope, resource, created_at, expires_at, used_at)
		VALUES (7, 1, 'c1', 'library:read', 'https://butaca-mcp.example.ts.net/mcp', '2026-10-01T00:00:00Z', '2999-01-01T00:00:00Z', '2999-01-01T00:00:00Z')`)
	d.Close()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd("grants")
	if err != nil || !strings.Contains(out, "alex@example.com") || !strings.Contains(out, "active") {
		t.Errorf("grants: %v\n%s", err, out)
	}
	if out, err := cmd("revoke", "7"); err != nil || !strings.Contains(out, "revoked grant 7") {
		t.Errorf("revoke: %v %s", err, out)
	}
	if _, err := cmd("revoke", "7"); err == nil {
		t.Error("revoked twice")
	}
	if out, _ := cmd("grants"); strings.Contains(out, "alex@example.com") {
		t.Errorf("a revoked grant listed without -all:\n%s", out)
	}
	if out, _ := cmd("grants", "-all"); !strings.Contains(out, "revoked (operator)") {
		t.Errorf("grants -all:\n%s", out)
	}
}
