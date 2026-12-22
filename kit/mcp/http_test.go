package mcp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHTTPHeaders(t *testing.T) {
	t.Parallel()
	s := echoServer()
	post := func(body string, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	code := func(w *httptest.ResponseRecorder) int {
		var r testResponse
		if json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Error == nil {
			return 0
		}
		return r.Error.Code
	}
	v := "MCP-Protocol-Version"
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"echo","arguments":{"s":"hi"},` + meta + `}}`
	list := `{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + meta + `}}`

	for _, tc := range []struct {
		name    string
		body    string
		headers []string
		status  int
		code    int
	}{
		{"call", call, []string{v, "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "echo"}, 200, 0},
		{"base64 name", call, []string{v, "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "=?base64?ZWNobw==?="}, 200, 0},
		{"no version header", call, []string{"Mcp-Method", "tools/call", "Mcp-Name", "echo"}, 400, codeHeaderMismatch},
		{"no method header", call, []string{v, "2026-07-28", "Mcp-Name", "echo"}, 400, codeHeaderMismatch},
		{"other method", call, []string{v, "2026-07-28", "Mcp-Method", "tools/list", "Mcp-Name", "echo"}, 400, codeHeaderMismatch},
		{"no name header", call, []string{v, "2026-07-28", "Mcp-Method", "tools/call"}, 400, codeHeaderMismatch},
		{"other name", call, []string{v, "2026-07-28", "Mcp-Method", "tools/call", "Mcp-Name", "fail"}, 400, codeHeaderMismatch},
		{"list", list, []string{v, "2026-07-28", "Mcp-Method", "tools/list"}, 200, 0},
		{"header says legacy", list, []string{v, "2025-11-25", "Mcp-Method", "tools/list"}, 400, codeHeaderMismatch},
		{"no _meta", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, []string{v, "2026-07-28", "Mcp-Method", "tools/list"}, 400, codeInvalidParams},
		{"unknown header version", list, []string{v, "2099-01-01", "Mcp-Method", "tools/list"}, 400, codeUnsupportedVersion},
		{"unknown method", `{"jsonrpc":"2.0","id":1,"method":"prompts/list","params":{` + meta + `}}`,
			[]string{v, "2026-07-28", "Mcp-Method", "prompts/list"}, 404, codeNoMethod},
		{"batch", `[` + list + `]`, []string{v, "2026-07-28", "Mcp-Method", "tools/list"}, 400, codeInvalidRequest},
		{"notification", `{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`, []string{v, "2026-07-28"}, 202, 0},
		// Initialize-era clients send what they always have.
		{"legacy", `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, []string{v, "2025-11-25"}, 200, 0},
		{"legacy, no header", `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil, 200, 0},
	} {
		w := post(tc.body, tc.headers...)
		if w.Code != tc.status || code(w) != tc.code {
			t.Errorf("%s: got %d %s, want %d code %d", tc.name, w.Code, w.Body, tc.status, tc.code)
		}
	}

	w := post(list, v, "2099-01-01", "Mcp-Method", "tools/list")
	var r struct {
		Error struct {
			Data struct {
				Supported []string
				Requested string
			}
		}
	}
	if json.Unmarshal(w.Body.Bytes(), &r) != nil || r.Error.Data.Requested != "2099-01-01" || len(r.Error.Data.Supported) != len(ProtocolVersions) {
		t.Errorf("unsupported version data: %s", w.Body)
	}
}
