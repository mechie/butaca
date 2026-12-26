package mcp

import (
	"strings"
	"testing"
)

func TestOwnedOn(t *testing.T) {
	t.Parallel()
	_, d := seededWith(t, `
		INSERT INTO entry_owned (entry_id, service, state, platform) VALUES
			(16, 'gog', 'owned', NULL), (16, 'physical', 'owned', 'Switch'), (4, 'epic', 'owned', NULL), (15, 'physical', 'not_owned', NULL);
		INSERT INTO passes (entry_id, status, service, platform) VALUES (16, 'done', 'physical', 'PS5');
		INSERT INTO entry_owned (entry_id, service, state) SELECT id, 'itch', 'owned' FROM library_entries WHERE user_id = 2 LIMIT 1`)
	l := library(t, d, "alex@example.com")
	entries := func(tool, args string) string {
		t.Helper()
		var out []string
		for i, line := range strings.Split(call(t, l, tool, args, false), "\n") {
			if cells := strings.Split(line, "\t"); i > 0 && len(cells) > 1 {
				if tool == "backlog" {
					cells = cells[1:]
				}
				out = append(out, cells[0]+": "+cells[len(cells)-1])
			}
		}
		return strings.Join(out, "; ")
	}
	const quiet, hollow = "16: gog, physical (Switch)", "4: epic, steam"
	for _, x := range []struct{ tool, args, want string }{
		{"search_library", `{"owned_on":["gog"]}`, quiet},
		{"search_library", `{"owned_on":["epic","physical"]}`, hollow + "; " + quiet},
		{"search_library", `{"owned_on":["itch"]}`, ""}, // Robin's
		{"search_library", `{"owned_on":["none"],"in_backlog":true}`, "15: "},
		{"search_library", `{"owned_on":["none","gog"],"in_backlog":true}`, quiet + "; 15: "},
		{"backlog", `{"owned_on":["gog"]}`, quiet},
		{"backlog", `{"owned_on":["none"]}`, "15: "},
	} {
		if got := entries(x.tool, x.args); got != x.want {
			t.Errorf("%s %s: %q, want %q", x.tool, x.args, got, x.want)
		}
	}
	if got := call(t, l, "backlog", `{"owned_on":["epic"]}`, false); got != "Nothing in the backlog matches." {
		t.Errorf("none on Epic: %s", got)
	}
	for _, tool := range []string{"search_library", "backlog"} {
		if got := call(t, l, tool, `{"owned_on":["gog","corner shop"]}`, true); !strings.HasPrefix(got, "owned_on must be any of steam, ") {
			t.Errorf("%s with an unknown store: %s", tool, got)
		}
	}
	wantLines(t, call(t, l, "entry", `{"id":"16"}`, false), "owned on: gog, physical (Switch)")
	// Its playthroughs' console, where the user hasn't said.
	_, d2 := seededWith(t, `INSERT INTO passes (entry_id, status, service, platform) VALUES (15, 'done', 'physical', 'PS5'), (15, 'done', 'physical', NULL)`)
	_, d3 := seededWith(t, `INSERT INTO entry_owned (entry_id, service, state) VALUES (15, 'physical', 'owned');
		INSERT INTO passes (entry_id, status, service, platform) VALUES (15, 'done', 'physical', 'Vita')`)
	wantLines(t, call(t, library(t, d3, "alex@example.com"), "entry", `{"id":"15"}`, false), "owned on: physical (Vita)")
	wantLines(t, call(t, library(t, d2, "alex@example.com"), "entry", `{"id":"15"}`, false), "owned on: physical (PS5)")
	if got := call(t, l, "entry", `{"id":"15"}`, false); strings.Contains(got, "owned on") {
		t.Errorf("owned nowhere: %s", got)
	}
}
