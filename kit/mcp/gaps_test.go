package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// TestRPCCodes pins the codes JSON-RPC and MCP give each error: clients
// match on the numbers.
func TestRPCCodes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ got, want int }{
		{codeParse, -32700}, {codeInvalidRequest, -32600}, {codeNoMethod, -32601}, {codeInvalidParams, -32602},
		{codeInternal, -32603}, {codeHeaderMismatch, -32020}, {codeUnsupportedVersion, -32022},
	} {
		if tc.got != tc.want {
			t.Errorf("code %d, want %d", tc.got, tc.want)
		}
	}
}

func TestReadLine(t *testing.T) {
	t.Parallel()
	read := func(input string) ([]string, error) {
		br := bufio.NewReaderSize(strings.NewReader(input), 64<<10)
		var lines []string
		for {
			line, err := readLine(br)
			if err != nil && !errors.Is(err, errLineTooLong) {
				if len(line) > 0 {
					lines = append(lines, string(line))
				}
				return lines, err
			}
			if errors.Is(err, errLineTooLong) {
				lines = append(lines, "too long")
				continue
			}
			lines = append(lines, fmt.Sprint(len(line)))
		}
	}
	// A line of maxLine bytes, its newline included, is read whole; a byte
	// more and it's skipped as too long, and the next line still read.
	long := strings.Repeat("x", maxLine-1)
	lines, err := read(long + "\n" + long + "x\nok\n" + long + "xx")
	if want := []string{fmt.Sprint(maxLine - 1), "too long", "2", "too long"}; !slices.Equal(lines, want) || err != io.EOF {
		t.Errorf("got %v %v, want %v", lines, err, want)
	}
	if lines, err := read("last"); !slices.Equal(lines, []string{"last"}) || err != io.EOF {
		t.Errorf("last line: %v %v", lines, err)
	}
}

// answer runs one line through the server as Serve would.
func answer(t *testing.T, s *Server, line string) string {
	t.Helper()
	out, err := json.Marshal(s.handleLine(t.Context(), []byte(line)))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestServerEdges(t *testing.T) {
	t.Parallel()
	var log bytes.Buffer
	s := echoServer()
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	s.Timeout = time.Minute
	s.Tools = append(s.Tools, Tool{Name: "upstream", InputSchema: Schema(nil),
		Call: func(context.Context, json.RawMessage) (string, error) {
			return "", fmt.Errorf("upstream: %w", context.DeadlineExceeded)
		}})

	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if got := answer(t, s, "["+strings.Repeat(ping+",", 9)+ping+"]"); strings.Count(got, `"result":{}`) != 10 {
		t.Errorf("batch of 10: %s", got)
	}
	if got := answer(t, s, "["+strings.Repeat(ping+",", 10)+ping+"]"); got != `{"jsonrpc":"2.0","id":null,"error":{"code":-32600,"message":"batch too large"}}` {
		t.Errorf("batch of 11: %s", got)
	}
	// A request that also carries a result is still a request.
	if got := answer(t, s, `{"jsonrpc":"2.0","id":2,"method":"ping","result":{}}`); got != `{"jsonrpc":"2.0","id":2,"result":{}}` {
		t.Errorf("request with a result: %s", got)
	}
	// Params and arguments may be left out.
	if got := answer(t, s, `{"jsonrpc":"2.0","id":3,"method":"initialize"}`); !strings.Contains(got, `"protocolVersion":"`+initializeVersions[0]+`"`) {
		t.Errorf("initialize without params: %s", got)
	}
	if got := answer(t, s, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"echo"}}`); got != `{"jsonrpc":"2.0","id":4,"result":{"content":[{"text":"","type":"text"}]}}` {
		t.Errorf("call without arguments: %s", got)
	}
	// A tool's own deadline error isn't the request running out of time.
	if got := answer(t, s, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"upstream"}}`); !strings.Contains(got, `"text":"upstream: context deadline exceeded"`) {
		t.Errorf("tool's deadline error: %s", got)
	}
	if !regexp.MustCompile(`tool=echo ms=\d+ failed=false\n`).MatchString(log.String()) ||
		!regexp.MustCompile(`tool=upstream ms=\d+ failed=true\n`).MatchString(log.String()) {
		t.Errorf("log:\n%s", log.String())
	}

	// Without a Timeout, a call has no deadline.
	s.Timeout = 0
	s.Tools = append(s.Tools, Tool{Name: "deadline", InputSchema: Schema(nil),
		Call: func(ctx context.Context, _ json.RawMessage) (string, error) {
			_, ok := ctx.Deadline()
			return fmt.Sprint(ok), nil
		}})
	if got := answer(t, s, `{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"deadline"}}`); !strings.Contains(got, `"text":"false"`) {
		t.Errorf("deadline without a timeout: %s", got)
	}

	if _, ok := (&Server{}).capabilities()["resources"]; ok {
		t.Error("resources offered with none to offer")
	}
}

func TestHTTPEdges(t *testing.T) {
	t.Parallel()
	s := echoServer()
	post := func(body, contentType string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(body))
		r.Header.Set("Content-Type", contentType)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		return w
	}
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if w := post(ping, "text/plain"); w.Code != http.StatusUnsupportedMediaType {
		t.Errorf("text/plain: %d %s", w.Code, w.Body)
	}
	if w := post(ping, "application/json; charset=utf-8"); w.Code != http.StatusOK {
		t.Errorf("JSON with a charset: %d %s", w.Code, w.Body)
	}
	// Batches are refused only in per-request versions.
	if w := post("["+ping+"]", "application/json"); w.Code != http.StatusOK || !strings.HasPrefix(w.Body.String(), `[{"jsonrpc":"2.0","id":1,"result":{}}]`) {
		t.Errorf("batch: %d %s", w.Code, w.Body)
	}
}
