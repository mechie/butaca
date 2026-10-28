// Package mcp is a minimal Model Context Protocol server: JSON-RPC 2.0
// over newline-delimited stdio, with tools and static resources. It
// implements what a read-only server needs (initialize, ping, tools/list,
// tools/call, resources/list, resources/read) and nothing it would have to
// send unprompted. library.go defines Butaca's tools.
//
// Spec: https://modelcontextprotocol.io/specification/2025-11-25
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
	"slices"
	"time"
)

// ProtocolVersions are the versions this server speaks, newest first. The
// tools and resources it uses are the same in all of them. Clients of
// 2026-07-28 (stateless) try server/discover first; its method-not-found
// error sends them back to initialize, as that version's spec asks.
var ProtocolVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}

// JSON-RPC error codes.
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeNoMethod       = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
)

// maxLine bounds one incoming message.
const maxLine = 1 << 20

// Tool is a tool the server offers. Call gets the raw arguments object and
// returns text for the model; an error is reported to the model as a
// failed call (isError), so it can correct itself.
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema map[string]any
	Call        func(ctx context.Context, args json.RawMessage) (string, error)
}

// Resource is a fixed text document the server offers.
type Resource struct {
	URI, Name, Title, Description, MIMEType string
	Text                                    string
}

// Server answers MCP requests. Its fields must not change while it serves.
type Server struct {
	Name, Title, Version string
	Instructions         string
	Tools                []Tool
	Resources            []Resource
	Timeout              time.Duration // per tool call; 0: none
	Log                  *slog.Logger  // never stdout: that's the protocol's
}

type request struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type response struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

var nullID = json.RawMessage("null")

// Serve reads one JSON-RPC message (or batch) per line from r and writes
// the responses to w, one per line, until r ends or ctx is done. Requests
// are handled one at a time, in order.
func (s *Server) Serve(ctx context.Context, r io.Reader, w io.Writer) error {
	br := bufio.NewReaderSize(r, 64<<10)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	for ctx.Err() == nil {
		line, err := readLine(br)
		if errors.Is(err, io.EOF) && len(line) == 0 {
			return nil
		}
		var out any
		switch {
		case errors.Is(err, errLineTooLong):
			out = errorResponse(nullID, codeParse, "message too large")
		case err != nil && !errors.Is(err, io.EOF):
			return err
		default:
			out = s.handleLine(ctx, line)
		}
		if out != nil {
			if err := enc.Encode(out); err != nil {
				return err
			}
		}
	}
	return ctx.Err()
}

var errLineTooLong = errors.New("line too long")

// readLine returns the next line without its newline. A line over maxLine
// is consumed and reported as errLineTooLong.
func readLine(br *bufio.Reader) ([]byte, error) {
	var line []byte
	for {
		chunk, err := br.ReadSlice('\n')
		if len(line)+len(chunk) > maxLine {
			for errors.Is(err, bufio.ErrBufferFull) {
				_, err = br.ReadSlice('\n')
			}
			if err != nil && !errors.Is(err, io.EOF) {
				return nil, err
			}
			return nil, errLineTooLong
		}
		line = append(line, chunk...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return bytes.TrimRight(line, "\r\n"), err
	}
}

// handleLine returns what to write for one line: a response, a batch of
// them, or nil.
func (s *Server) handleLine(ctx context.Context, line []byte) any {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return nil
	}
	if line[0] == '[' {
		// Batches are in 2025-03-26 only, but cost little to accept.
		var batch []json.RawMessage
		if err := json.Unmarshal(line, &batch); err != nil {
			return errorResponse(nullID, codeParse, "parse error")
		}
		if len(batch) == 0 {
			return errorResponse(nullID, codeInvalidRequest, "empty batch")
		}
		var out []*response
		for _, m := range batch {
			if r := s.handleMessage(ctx, m); r != nil {
				out = append(out, r)
			}
		}
		if len(out) == 0 {
			return nil
		}
		return out
	}
	if !json.Valid(line) {
		return errorResponse(nullID, codeParse, "parse error")
	}
	if r := s.handleMessage(ctx, line); r != nil {
		return r
	}
	return nil
}

// handleMessage handles one request or notification; a notification, or a
// response from the client, gets nil.
func (s *Server) handleMessage(ctx context.Context, msg json.RawMessage) *response {
	var req request
	if err := json.Unmarshal(msg, &req); err != nil {
		return errorResponse(nullID, codeInvalidRequest, "invalid request")
	}
	isNotification := req.ID == nil
	if req.Method == "" && !isNotification {
		// A response to a request we never send, or garbage.
		var probe map[string]json.RawMessage
		_ = json.Unmarshal(msg, &probe)
		if _, ok := probe["result"]; ok {
			return nil
		}
		if _, ok := probe["error"]; ok {
			return nil
		}
	}
	if req.JSONRPC != "2.0" || req.Method == "" || (!isNotification && !validID(req.ID)) {
		if isNotification {
			return nil
		}
		id := req.ID
		if !validID(id) {
			id = nullID
		}
		return errorResponse(id, codeInvalidRequest, "invalid request")
	}
	if isNotification {
		// notifications/initialized, notifications/cancelled (requests run
		// one at a time and briefly) and anything else: nothing to do.
		return nil
	}
	result, rerr := s.safeDispatch(ctx, req.Method, req.Params)
	if rerr != nil {
		return &response{JSONRPC: "2.0", ID: req.ID, Error: rerr}
	}
	return &response{JSONRPC: "2.0", ID: req.ID, Result: result}
}

// validID: MCP request IDs are strings or numbers, never null.
func validID(id json.RawMessage) bool {
	if len(id) == 0 {
		return false
	}
	switch id[0] {
	case '"':
		var s string
		return json.Unmarshal(id, &s) == nil
	case '-', '0', '1', '2', '3', '4', '5', '6', '7', '8', '9':
		var n json.Number
		return json.Unmarshal(id, &n) == nil
	}
	return false
}

func errorResponse(id json.RawMessage, code int, msg string) *response {
	return &response{JSONRPC: "2.0", ID: id, Error: &rpcError{Code: code, Message: msg}}
}

// safeDispatch keeps a bug in one handler from ending the session.
func (s *Server) safeDispatch(ctx context.Context, method string, params json.RawMessage) (result any, rerr *rpcError) {
	defer func() {
		if v := recover(); v != nil {
			if s.Log != nil {
				s.Log.Error("mcp handler panicked", "method", method, "panic", fmt.Sprint(v))
			}
			result, rerr = nil, &rpcError{Code: codeInternal, Message: "internal error"}
		}
	}()
	return s.dispatch(ctx, method, params)
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (any, *rpcError) {
	switch method {
	case "initialize":
		return s.initialize(params)
	case "ping":
		return struct{}{}, nil
	case "tools/list":
		return s.listTools(), nil
	case "tools/call":
		return s.callTool(ctx, params)
	case "resources/list":
		return s.listResources(), nil
	case "resources/templates/list":
		return map[string]any{"resourceTemplates": []any{}}, nil
	case "resources/read":
		return s.readResource(params)
	}
	return nil, &rpcError{Code: codeNoMethod, Message: "method not found: " + method}
}

func decodeParams(params json.RawMessage, v any) *rpcError {
	if len(params) == 0 || string(params) == "null" {
		params = json.RawMessage("{}")
	}
	if err := json.Unmarshal(params, v); err != nil {
		return &rpcError{Code: codeInvalidParams, Message: "invalid params: " + err.Error()}
	}
	return nil
}

func (s *Server) initialize(params json.RawMessage) (any, *rpcError) {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
		ClientInfo      struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"clientInfo"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	// The client's version if we speak it, else our latest; the client
	// disconnects if it can't use that.
	version := ProtocolVersions[0]
	if slices.Contains(ProtocolVersions, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	if s.Log != nil {
		s.Log.Info("mcp initialize", "client", p.ClientInfo.Name, "client_version", p.ClientInfo.Version,
			"requested", p.ProtocolVersion, "protocol", version)
	}
	caps := map[string]any{"tools": map[string]any{}}
	if len(s.Resources) > 0 {
		caps["resources"] = map[string]any{}
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    caps,
		"serverInfo":      map[string]any{"name": s.Name, "title": s.Title, "version": s.Version},
		"instructions":    s.Instructions,
	}, nil
}

// The tools only read local data, the same on every call.
var readOnlyAnnotations = map[string]any{
	"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false,
}

func (s *Server) listTools() any {
	tools := make([]map[string]any, len(s.Tools))
	for i, t := range s.Tools {
		tools[i] = map[string]any{
			"name": t.Name, "title": t.Title, "description": t.Description,
			"inputSchema": t.InputSchema, "annotations": readOnlyAnnotations,
		}
	}
	return map[string]any{"tools": tools}
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	i := slices.IndexFunc(s.Tools, func(t Tool) bool { return t.Name == p.Name })
	if i < 0 {
		return nil, &rpcError{Code: codeInvalidParams, Message: "unknown tool: " + p.Name}
	}
	if len(p.Arguments) == 0 || string(p.Arguments) == "null" {
		p.Arguments = json.RawMessage("{}")
	}
	if s.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.Timeout)
		defer cancel()
	}
	start := time.Now()
	text, err := s.Tools[i].Call(ctx, p.Arguments)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() != nil {
		err = fmt.Errorf("gave up after %s: narrow the request", s.Timeout)
	}
	if s.Log != nil {
		s.Log.Info("mcp tool call", "tool", p.Name, "ms", time.Since(start).Milliseconds(), "failed", err != nil)
	}
	if err != nil {
		return toolResult(err.Error(), true), nil
	}
	return toolResult(text, false), nil
}

func toolResult(text string, isError bool) map[string]any {
	r := map[string]any{"content": []map[string]any{{"type": "text", "text": text}}}
	if isError {
		r["isError"] = true
	}
	return r
}

func (s *Server) listResources() any {
	res := make([]map[string]any, len(s.Resources))
	for i, r := range s.Resources {
		res[i] = map[string]any{
			"uri": r.URI, "name": r.Name, "title": r.Title,
			"description": r.Description, "mimeType": r.MIMEType,
		}
	}
	return map[string]any{"resources": res}
}

func (s *Server) readResource(params json.RawMessage) (any, *rpcError) {
	var p struct {
		URI string `json:"uri"`
	}
	if err := decodeParams(params, &p); err != nil {
		return nil, err
	}
	for _, r := range s.Resources {
		if r.URI == p.URI {
			return map[string]any{"contents": []map[string]any{{"uri": r.URI, "mimeType": r.MIMEType, "text": r.Text}}}, nil
		}
	}
	return nil, &rpcError{Code: codeInvalidParams, Message: "resource not found: " + p.URI}
}
