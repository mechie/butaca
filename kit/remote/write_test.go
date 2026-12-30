package remote

import (
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

// connectWrite runs the flow as login, allowing changes.
func (e *env) connectWrite(login string) tokens {
	e.t.Helper()
	if e.clientID == "" {
		e.clientID = e.register()
	}
	verifier, challenge := pkce()
	tk, w := e.exchange(e.clientID, e.consentWith(login, e.clientID, challenge, "", "write"), verifier)
	if w.Code != http.StatusOK || tk.scope != "library:read library:write" {
		e.t.Fatalf("token exchange: %d %s", w.Code, w.Body)
	}
	if tk, w = e.refresh(e.clientID, tk.refresh); w.Code != http.StatusOK || tk.scope != "library:read library:write" {
		e.t.Fatalf("refresh: %d %s", w.Code, w.Body)
	}
	// Whether it may write goes by the real clock, which will be past the
	// year the connection gets on the tests' clock.
	if _, err := e.rw.Exec(`UPDATE oauth_grants SET expires_at = '9999-12-31T23:59:59Z' WHERE scope = 'library:read library:write'`); err != nil {
		e.t.Fatal(err)
	}
	return tk
}

var actionRE = regexp.MustCompile(`Action (\S+): undo_action`)

func TestWriteConnection(t *testing.T) {
	t.Parallel()
	e := newEnv(t, Limits{})

	// The 401 names both scopes, so a client asks for both.
	if w := e.do(http.MethodPost, "/mcp", "application/json", `{}`); !strings.Contains(w.Header().Get("WWW-Authenticate"), `scope="library:read library:write"`) {
		t.Errorf("challenge: %q", w.Header().Get("WWW-Authenticate"))
	}

	// A read-only connection isn't offered the write tools.
	ro := e.connect(alex)
	if list := e.rpc(ro.access, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String(); strings.Contains(list, "finish_pass") {
		t.Error("read-only connection lists write tools")
	}
	if out := e.rpc(ro.access, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"finish_pass","arguments":{"title":"Paper Moons"}}}`).Body.String(); !strings.Contains(out, "unknown tool") {
		t.Errorf("read-only finish_pass: %s", out)
	}

	rw := e.connectWrite(alex)
	list := e.rpc(rw.access, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`).Body.String()
	for _, want := range []string{`"name":"finish_pass"`, `"name":"undo_action"`, `"destructiveHint":true`, `"name":"search_library"`} {
		if !strings.Contains(list, want) {
			t.Errorf("tools/list lacks %s", want)
		}
	}
	if !strings.Contains(e.rpc(rw.access, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25"}}`).Body.String(), "undo_action takes it back") {
		t.Error("instructions don't mention undo")
	}

	// Finishing the season in progress, with a score and a companion.
	out, _ := e.callTool(rw.access, "finish_pass", `{"title":"paper moons","season":2,"score":6,"with":["Sam","Jordan"],"date":"2026-10-27"}`)
	for _, want := range []string{"Finished Paper Moons", "Score: 6", "Jordan", "undo_action"} {
		if !strings.Contains(out, want) {
			t.Errorf("finish_pass answer lacks %q:\n%s", want, out)
		}
	}
	finished := actionRE.FindStringSubmatch(out)
	if finished == nil {
		t.Fatalf("no action id:\n%s", out)
	}
	if again, _ := e.callTool(rw.access, "finish_pass", `{"title":"Paper Moons","season":2,"date":"2026-10-27"}`); !strings.Contains(again, "Nothing changed") {
		t.Errorf("finishing again: %s", again)
	}
	// People are never made by a pass; unknown ones are refused (an alias
	// is known in any case).
	if out, _ := e.callTool(rw.access, "start_pass", `{"title":"Northbound","with":["Casey","s"]}`); !strings.Contains(out, "not people in the library: Casey.") || !strings.Contains(out, "Jordan") {
		t.Errorf("unknown companion: %s", out)
	}
	// A field the tool doesn't take is refused, not ignored.
	if out, _ := e.callTool(rw.access, "start_pass", `{"title":"Northbound","score":7}`); !strings.Contains(out, "invalid arguments") {
		t.Errorf("start_pass with a score: %s", out)
	}
	if out, _ := e.callTool(rw.access, "start_pass", `{"title":"Nowhere To Be Found"}`); !strings.Contains(out, "no entry titled") {
		t.Errorf("unknown title: %s", out)
	}

	// Taking a game off the backlog keeps it in the library.
	out, _ = e.callTool(rw.access, "take_off_backlog", `{"entry_id":"`+e.ids.Encode(15)+`"}`)
	if !strings.Contains(out, "Took Starfall Tactics off the backlog") || strings.Contains(out, "Trash") {
		t.Errorf("take off: %s", out)
	}
	dropped := actionRE.FindStringSubmatch(out)
	if dropped == nil {
		t.Fatalf("no action id:\n%s", out)
	}
	if again, _ := e.callTool(rw.access, "take_off_backlog", `{"entry_id":"`+e.ids.Encode(15)+`"}`); !strings.Contains(again, "Nothing changed") {
		t.Errorf("taking off twice: %s", again)
	}

	// Another user's connection can't undo it; this one can, once.
	robinRW := e.connectWrite(robin)
	if out, _ := e.callTool(robinRW.access, "undo_action", `{"action_id":"`+dropped[1]+`"}`); !strings.Contains(out, "no such action") {
		t.Errorf("robin undoing alex's action: %s", out)
	}
	if out, _ := e.callTool(rw.access, "undo_action", `{"action_id":"`+dropped[1]+`"}`); !strings.Contains(out, "Undone: Took Starfall Tactics") {
		t.Errorf("undo: %s", out)
	}
	if out, _ := e.callTool(rw.access, "undo_action", `{"action_id":"`+dropped[1]+`"}`); !strings.Contains(out, "undone already") {
		t.Errorf("undo twice: %s", out)
	}
	var inBacklog bool
	e.rw.QueryRow(`SELECT in_backlog AND deleted_at IS NULL FROM library_entries WHERE id = 15`).Scan(&inBacklog)
	if !inBacklog {
		t.Error("undoing didn't put the game back on the backlog")
	}

	// Settings lists the connection's actions; the entry's history names it.
	var grant int64
	e.rw.QueryRow(`SELECT grant_id FROM agent_actions ORDER BY id LIMIT 1`).Scan(&grant)
	page := e.appReq(alex, http.MethodGet, "/settings/connections/"+e.ids.Encode(grant), nil, "same-origin").Body.String()
	for _, want := range []string{"Finished Paper Moons", "Took Starfall Tactics off the backlog", "Undone by the assistant", "/settings/actions/" + finished[1] + "/undo"} {
		if !strings.Contains(page, want) {
			t.Errorf("activity page lacks %q", want)
		}
	}
	if !strings.Contains(e.appReq(alex, http.MethodGet, "/entries/"+e.ids.Encode(6)+"/history", nil, "same-origin").Body.String(), "via Claude") {
		t.Error("history doesn't name the assistant")
	}
	if w := e.appReq(robin, http.MethodGet, "/settings/connections/"+e.ids.Encode(grant), nil, "same-origin"); w.Code != http.StatusNotFound {
		t.Errorf("robin's view of alex's connection: %d", w.Code)
	}

	// Undoing from Settings: the confirm page says what happens, then it's done.
	confirm := e.appReq(alex, http.MethodGet, "/settings/actions/"+finished[1]+"/undo", nil, "same-origin").Body.String()
	if !strings.Contains(confirm, "Undo what Claude did: Finished Paper Moons") || !strings.Contains(confirm, "Its changes to Paper Moons are undone.") {
		t.Errorf("undo confirm:\n%s", confirm)
	}
	if w := e.appReq(alex, http.MethodPost, "/settings/actions/"+finished[1]+"/undo", nil, "same-origin"); w.Code != http.StatusSeeOther {
		t.Errorf("undo from Settings: %d %s", w.Code, w.Body)
	}
	var status string
	e.rw.QueryRow(`SELECT status FROM passes WHERE id = 8`).Scan(&status)
	if status != "in_progress" {
		t.Errorf("season 2 after undo: %s", status)
	}
}

// A request past its run time writes nothing, however far it got.
func TestWriteAfterDeadline(t *testing.T) {
	t.Parallel()
	limits := DefaultLimits
	limits.Run = time.Nanosecond
	e := newEnv(t, limits)
	rw := e.connectWrite(alex)
	e.rpc(rw.access, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"start_pass","arguments":{"title":"Paper Moons","season":1,"date":"2026-12"}}}`)
	var n int
	if err := e.rw.QueryRow(`SELECT count(*) FROM agent_actions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d actions recorded past the deadline, %v", n, err)
	}
}
