package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// client talks to a Server over in-memory pipes, as an MCP client would
// over a child process's stdin and stdout.
type client struct {
	t    *testing.T
	in   *io.PipeWriter
	out  *bufio.Scanner
	done chan error
}

func connect(t *testing.T, s *Server) *client {
	t.Helper()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	c := &client{t: t, in: inW, out: bufio.NewScanner(outR), done: make(chan error, 1)}
	c.out.Buffer(nil, 4<<20)
	go func() {
		err := s.Serve(context.Background(), inR, outW)
		outW.Close()
		c.done <- err
	}()
	t.Cleanup(func() { inW.Close() })
	return c
}

func (c *client) send(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

// recv returns the next line the server wrote.
func (c *client) recv() string {
	c.t.Helper()
	line := make(chan string, 1)
	go func() {
		if c.out.Scan() {
			line <- c.out.Text()
		}
		close(line)
	}()
	select {
	case l, ok := <-line:
		if !ok {
			c.t.Fatal("server closed its output")
		}
		return l
	case <-time.After(10 * time.Second):
		c.t.Fatal("no response")
	}
	return ""
}

type testResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

func (c *client) roundTrip(line string) testResponse {
	c.t.Helper()
	c.send(line)
	var r testResponse
	raw := c.recv()
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		c.t.Fatalf("response %q: %v", raw, err)
	}
	if r.JSONRPC != "2.0" {
		c.t.Errorf("response without jsonrpc 2.0: %s", raw)
	}
	return r
}

func echoServer() *Server {
	return &Server{
		Name: "test", Version: "1", Instructions: "Be brief.", Log: slog.New(slog.DiscardHandler),
		Tools: []Tool{
			{Name: "echo", Description: "Echoes.", InputSchema: object(map[string]any{"s": map[string]any{"type": "string"}}),
				Call: func(_ context.Context, args json.RawMessage) (string, error) {
					var a struct {
						S string `json:"s"`
					}
					if err := decodeArgs(args, &a); err != nil {
						return "", err
					}
					return a.S, nil
				}},
			{Name: "fail", Description: "Fails.", InputSchema: object(nil),
				Call: func(context.Context, json.RawMessage) (string, error) { return "", errors.New("it broke") }},
			{Name: "panic", Description: "Panics.", InputSchema: object(nil),
				Call: func(context.Context, json.RawMessage) (string, error) { panic("boom") }},
			{Name: "slow", Description: "Waits for its context.", InputSchema: object(nil),
				Call: func(ctx context.Context, _ json.RawMessage) (string, error) {
					<-ctx.Done()
					return "", ctx.Err()
				}},
		},
		Resources: []Resource{{URI: "test://doc", Name: "doc", MIMEType: "text/plain", Text: "hello"}},
		Timeout:   50 * time.Millisecond,
	}
}

func TestInitialize(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ requested, want string }{
		{"2025-11-25", "2025-11-25"},
		{"2025-06-18", "2025-06-18"},
		{"2024-11-05", "2024-11-05"},
		{"2026-07-28", initializeVersions[0]}, // has no initialize: our latest that does
		{"1999-01-01", initializeVersions[0]},
	} {
		c := connect(t, echoServer())
		r := c.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"` + tc.requested +
			`","capabilities":{},"clientInfo":{"name":"test","version":"0"}}}`)
		var res struct {
			ProtocolVersion string                     `json:"protocolVersion"`
			Capabilities    map[string]json.RawMessage `json:"capabilities"`
			ServerInfo      struct{ Name, Version string }
			Instructions    string
		}
		if r.Error != nil || json.Unmarshal(r.Result, &res) != nil {
			t.Fatalf("initialize: %+v", r)
		}
		if res.ProtocolVersion != tc.want {
			t.Errorf("requested %s: got %s, want %s", tc.requested, res.ProtocolVersion, tc.want)
		}
		if string(r.ID) != "1" || res.ServerInfo.Name != "test" || res.Instructions != "Be brief." ||
			res.Capabilities["tools"] == nil || res.Capabilities["resources"] == nil {
			t.Errorf("initialize result: %s", r.Result)
		}
	}
}

func TestRoundTrips(t *testing.T) {
	t.Parallel()
	c := connect(t, echoServer())
	c.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`)
	// Notifications get no response: the next line answers the ping.
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`)
	c.send(`{"jsonrpc":"2.0","id":7,"result":{}}`) // a response from the client
	c.send(``)
	if r := c.roundTrip(`{"jsonrpc":"2.0","id":"p-1","method":"ping"}`); string(r.ID) != `"p-1"` || string(r.Result) != `{}` {
		t.Errorf("ping: %+v", r)
	}

	r := c.roundTrip(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`)
	var list struct {
		Tools []struct {
			Name        string
			InputSchema map[string]any `json:"inputSchema"`
			Annotations map[string]any
		}
	}
	if err := json.Unmarshal(r.Result, &list); err != nil || len(list.Tools) != 4 {
		t.Fatalf("tools/list: %s", r.Result)
	}
	for _, tool := range list.Tools {
		if tool.InputSchema["type"] != "object" || tool.Annotations["readOnlyHint"] != true {
			t.Errorf("tool %s: %+v", tool.Name, tool)
		}
	}

	call := func(id, name, args string) (string, bool) {
		t.Helper()
		r := c.roundTrip(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`)
		if r.Error != nil || string(r.ID) != id {
			t.Fatalf("tools/call %s: %+v", name, r)
		}
		var res struct {
			Content []struct{ Type, Text string }
			IsError bool `json:"isError"`
		}
		if err := json.Unmarshal(r.Result, &res); err != nil || len(res.Content) != 1 || res.Content[0].Type != "text" {
			t.Fatalf("tools/call %s: %s", name, r.Result)
		}
		return res.Content[0].Text, res.IsError
	}
	if text, isErr := call("3", "echo", `{"s":"héllo <b>\n"}`); text != "héllo <b>\n" || isErr {
		t.Errorf("echo: %q %v", text, isErr)
	}
	if text, isErr := call("4", "echo", `null`); text != "" || isErr {
		t.Errorf("echo without arguments: %q %v", text, isErr)
	}
	if text, isErr := call("5", "echo", `{"x":1}`); !isErr || !strings.Contains(text, "unknown field") {
		t.Errorf("unknown argument: %q %v", text, isErr)
	}
	if text, isErr := call("6", "fail", `{}`); !isErr || text != "it broke" {
		t.Errorf("fail: %q %v", text, isErr)
	}
	if text, isErr := call("7", "slow", `{}`); !isErr || !strings.Contains(text, "gave up after 50ms") {
		t.Errorf("slow: %q %v", text, isErr)
	}
	if r := c.roundTrip(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"panic"}}`); r.Error == nil || r.Error.Code != codeInternal {
		t.Errorf("panic: %+v", r)
	}

	r = c.roundTrip(`{"jsonrpc":"2.0","id":9,"method":"resources/list"}`)
	if !strings.Contains(string(r.Result), `"uri":"test://doc"`) {
		t.Errorf("resources/list: %s", r.Result)
	}
	r = c.roundTrip(`{"jsonrpc":"2.0","id":10,"method":"resources/read","params":{"uri":"test://doc"}}`)
	if !strings.Contains(string(r.Result), `"text":"hello"`) {
		t.Errorf("resources/read: %s", r.Result)
	}

	// Errors.
	for _, tc := range []struct {
		line, id string
		code     int
	}{
		{`{"jsonrpc":"2.0","id":11,"method":"resources/read","params":{"uri":"test://nope"}}`, "11", codeInvalidParams},
		{`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"nope"}}`, "12", codeInvalidParams},
		{`{"jsonrpc":"2.0","id":13,"method":"tools/call","params":[1]}`, "13", codeInvalidParams},
		{`{"jsonrpc":"2.0","id":14,"method":"prompts/list"}`, "14", codeNoMethod},
		{`{"jsonrpc":"2.0","id":15,"method":"server/discover","params":{}}`, "15", codeInvalidParams}, // without _meta
		{`{"jsonrpc":"2.0","id":16,"method":`, "null", codeParse},
		{`not json`, "null", codeParse},
		{`{"id":17,"method":"ping"}`, "17", codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":null,"method":"ping"}`, "null", codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":{"a":1},"method":"ping"}`, "null", codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":18}`, "18", codeInvalidRequest},
		{`42`, "null", codeInvalidRequest},
		{`[]`, "null", codeInvalidRequest},
		{`[` + strings.Repeat(`{"jsonrpc":"2.0","id":1,"method":"ping"},`, maxBatch) + `{"jsonrpc":"2.0","id":1,"method":"ping"}]`, "null", codeInvalidRequest},
		{`{"jsonrpc":"2.0","id":19,"method":"ping"}` + strings.Repeat(" ", maxLine), "null", codeParse},
	} {
		r := c.roundTrip(tc.line)
		if r.Error == nil || r.Error.Code != tc.code || string(r.ID) != tc.id {
			t.Errorf("%.60s: got %+v (id %s), want code %d id %s", tc.line, r.Error, r.ID, tc.code, tc.id)
		}
	}

	// Batches (2025-03-26): responses for the requests only.
	c.send(`[{"jsonrpc":"2.0","id":20,"method":"ping"},{"jsonrpc":"2.0","method":"notifications/initialized"},{"jsonrpc":"2.0","id":21,"method":"nope"}]`)
	var batch []testResponse
	if err := json.Unmarshal([]byte(c.recv()), &batch); err != nil || len(batch) != 2 ||
		string(batch[0].ID) != "20" || batch[1].Error == nil || batch[1].Error.Code != codeNoMethod {
		t.Errorf("batch: %+v %v", batch, err)
	}
	c.send(`[{"jsonrpc":"2.0","method":"notifications/initialized"}]`)
	if r := c.roundTrip(`{"jsonrpc":"2.0","id":22,"method":"ping"}`); string(r.ID) != "22" {
		t.Errorf("after a notification-only batch: %+v", r)
	}

	// The session still works, and ends cleanly with its input.
	c.in.Close()
	select {
	case err := <-c.done:
		if err != nil {
			t.Errorf("Serve: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("Serve didn't return at end of input")
	}
}

func TestServeLastLineWithoutNewline(t *testing.T) {
	t.Parallel()
	var out strings.Builder
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\r\n" + `{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if err := echoServer().Serve(context.Background(), in, &out); err != nil {
		t.Fatal(err)
	}
	want := `{"jsonrpc":"2.0","id":1,"result":{}}` + "\n" + `{"jsonrpc":"2.0","id":2,"result":{}}` + "\n"
	if out.String() != want {
		t.Errorf("got %q, want %q", out.String(), want)
	}
}

// meta is the _meta a 2026-07-28 client sends with every request.
const meta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},` +
	`"io.modelcontextprotocol/clientInfo":{"name":"t","version":"0"}}`

func TestPerRequest(t *testing.T) {
	t.Parallel()
	c := connect(t, echoServer())
	r := c.roundTrip(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + meta + `}}`)
	var disc struct {
		ResultType        string                     `json:"resultType"`
		SupportedVersions []string                   `json:"supportedVersions"`
		Capabilities      map[string]json.RawMessage `json:"capabilities"`
		Instructions      string
		TTLMs             int64  `json:"ttlMs"`
		CacheScope        string `json:"cacheScope"`
		Meta              struct {
			ServerInfo struct{ Name string } `json:"io.modelcontextprotocol/serverInfo"`
		} `json:"_meta"`
	}
	if r.Error != nil || json.Unmarshal(r.Result, &disc) != nil {
		t.Fatalf("discover: %+v", r)
	}
	if disc.ResultType != "complete" || len(disc.SupportedVersions) != 1 || disc.SupportedVersions[0] != "2026-07-28" ||
		disc.Capabilities["tools"] == nil || disc.Instructions != "Be brief." || disc.TTLMs <= 0 ||
		disc.CacheScope != "private" || disc.Meta.ServerInfo.Name != "test" {
		t.Errorf("discover: %s", r.Result)
	}

	// No initialize first: every request stands alone.
	r = c.roundTrip(`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{` + meta + `}}`)
	if s := string(r.Result); r.Error != nil || !strings.Contains(s, `"name":"echo"`) || !strings.Contains(s, `"resultType":"complete"`) ||
		!strings.Contains(s, `"cacheScope":"private"`) {
		t.Errorf("tools/list: %+v %s", r.Error, r.Result)
	}
	r = c.roundTrip(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"echo","arguments":{"s":"hi"},` + meta + `}}`)
	if s := string(r.Result); r.Error != nil || !strings.Contains(s, `"text":"hi"`) || !strings.Contains(s, `"resultType":"complete"`) ||
		strings.Contains(s, "ttlMs") || !strings.Contains(s, "serverInfo") {
		t.Errorf("tools/call: %+v %s", r.Error, r.Result)
	}

	for _, tc := range []struct {
		line string
		code int
	}{
		{`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2099-01-01","io.modelcontextprotocol/clientCapabilities":{}}}}`, codeUnsupportedVersion},
		{`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`, codeInvalidParams},
		{`{"jsonrpc":"2.0","id":4,"method":"ping","params":{` + meta + `}}`, codeNoMethod},
		{`{"jsonrpc":"2.0","id":4,"method":"initialize","params":{` + meta + `}}`, codeNoMethod},
	} {
		if r := c.roundTrip(tc.line); r.Error == nil || r.Error.Code != tc.code || string(r.ID) != "4" {
			t.Errorf("%.90s: got %+v, want code %d", tc.line, r.Error, tc.code)
		}
	}

	// A legacy request on the same connection is still served as before.
	if r := c.roundTrip(`{"jsonrpc":"2.0","id":5,"method":"tools/list"}`); r.Error != nil || strings.Contains(string(r.Result), "resultType") {
		t.Errorf("legacy tools/list: %+v %s", r.Error, r.Result)
	}
}

// Calls left when the request's time is up aren't started.
func TestCallAfterDeadline(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res, rerr := echoServer().callTool(ctx, json.RawMessage(`{"name":"echo","arguments":{"s":"hi"}}`))
	if rerr != nil || res["isError"] != true {
		t.Errorf("call after the deadline: %v, %v", res, rerr)
	}
}
