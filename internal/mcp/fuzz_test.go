package mcp

import (
	"bytes"
	"encoding/json"
	"testing"
)

// Remote MCP hands each request body to handleLine, so its input is
// whatever an authorized client sends. Every answer must be JSON-RPC 2.0:
// an object (or, for a batch, an array of them) with the version, an ID
// that is a string, a number or null, and exactly one of result and error.
func FuzzHandleLine(f *testing.F) {
	for _, s := range []string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"x","version":"1"}}}`,
		`{"jsonrpc":"2.0","id":"a","method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"echo","arguments":{"s":"hi"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nope"}}`,
		`{"jsonrpc":"2.0","id":4,"method":"resources/list"}`,
		`{"jsonrpc":"2.0","id":5,"method":"resources/read","params":{"uri":"x"}}`,
		`{"jsonrpc":"2.0","id":6,"method":"ping"}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`[{"jsonrpc":"2.0","id":1,"method":"ping"},{"jsonrpc":"2.0","method":"x"}]`,
		`{"jsonrpc":"2.0","id":null,"method":"ping"}`, `{"jsonrpc":"2.0","id":{},"method":"ping"}`,
		`{"jsonrpc":"2.0","id":7,"result":{}}`, `[]`, `[1]`, `{`, `null`, `"x"`, `42`,
	} {
		f.Add([]byte(s))
	}
	s := echoServer()
	f.Fuzz(func(t *testing.T, line []byte) {
		out := s.handleLine(t.Context(), line)
		if out == nil {
			return
		}
		b, err := json.Marshal(out)
		if err != nil {
			t.Fatalf("answer to %q doesn't marshal: %v", line, err)
		}
		var msgs []map[string]json.RawMessage
		if bytes.HasPrefix(b, []byte("[")) {
			if err := json.Unmarshal(b, &msgs); err != nil || len(msgs) == 0 {
				t.Fatalf("batch answer to %q: %s", line, b)
			}
		} else {
			var m map[string]json.RawMessage
			if err := json.Unmarshal(b, &m); err != nil {
				t.Fatalf("answer to %q: %s", line, b)
			}
			msgs = append(msgs, m)
		}
		for _, m := range msgs {
			if string(m["jsonrpc"]) != `"2.0"` {
				t.Fatalf("answer to %q lacks the version: %s", line, b)
			}
			id, ok := m["id"]
			if !ok || !(string(id) == "null" || validID(id)) {
				t.Fatalf("answer to %q has a bad id: %s", line, b)
			}
			_, res := m["result"]
			_, rerr := m["error"]
			if res == rerr {
				t.Fatalf("answer to %q needs exactly one of result and error: %s", line, b)
			}
		}
	})
}
