// Package mcp is a minimal Model Context Protocol server: JSON-RPC 2.0
// over newline-delimited stdio or Streamable HTTP, with tools and static
// resources. It implements what a read-only server needs (server/discover,
// tools/list, tools/call, resources/list, resources/read, and initialize
// and ping for older clients) and nothing it would have to send
// unprompted. library.go defines Butaca's tools.
//
// It speaks both eras of the protocol, chosen per request as the spec's
// dual-era servers do: a request whose _meta names its protocol version
// is served by 2026-07-28's rules
// (https://modelcontextprotocol.io/specification/2026-07-28), anything
// else by those of the version initialize negotiated
// (https://modelcontextprotocol.io/specification/2025-11-25).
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
	"slices"
	"time"
)

// The versions this server speaks, newest first. Per-request versions
// carry the version and the client's capabilities in every request's
// _meta; the others negotiate once, in initialize. The tools and resources
// are the same in all of them.
var (
	perRequestVersions = []string{"2026-07-28"}
	initializeVersions = []string{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
	ProtocolVersions   = slices.Concat(perRequestVersions, initializeVersions)
)

const (
	codeParse              = -32700
	codeInvalidRequest     = -32600
	codeNoMethod           = -32601
	codeInvalidParams      = -32602
	codeInternal           = -32603
	codeHeaderMismatch     = -32020
	codeUnsupportedVersion = -32022
)

// Request _meta keys of per-request versions.
const (
	metaVersion      = "io.modelcontextprotocol/protocolVersion"
	metaCapabilities = "io.modelcontextprotocol/clientCapabilities"
	metaClientInfo   = "io.modelcontextprotocol/clientInfo"
)

// listTTL is how long a per-request client may keep a list or discovery
// result: they change only with a new release of the server.
const listTTL = time.Hour

// maxLine bounds one incoming message.
const maxLine = 1 << 20

// Tool is a tool the server offers. Call gets the raw arguments object and
// returns text for the model; an error is reported to the model as a
// failed call (isError), so it can correct itself. Annotations are its
// hints to the client; nil: it only reads local data (ReadOnly).
type Tool struct {
	Name        string
	Title       string
	Description string
	InputSchema map[string]any
	Annotations map[string]any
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
	Log                  *slog.Logger  // required; never stdout: that's the protocol's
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
	Data    any    `json:"data,omitempty"`
	status  int    // over HTTP, when not 200
}

func unsupportedVersion(requested string) *rpcError {
	return &rpcError{Code: codeUnsupportedVersion, Message: "unsupported protocol version", status: http.StatusBadRequest,
		Data: map[string]any{"supported": ProtocolVersions, "requested": requested}}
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

// maxBatch is how many messages a batch can hold: each answer is kept
// until the batch is done, and counts as one request against the limits.
const maxBatch = 10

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
		if len(batch) > maxBatch {
			return errorResponse(nullID, codeInvalidRequest, "batch too large")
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
	var result any
	var rerr *rpcError
	if m, ok := perRequestMeta(req.Method, req.Params); ok {
		result, rerr = s.perRequest(ctx, req.Method, req.Params, m)
	} else {
		result, rerr = s.safeDispatch(ctx, req.Method, req.Params)
	}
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
func (s *Server) safeDispatch(ctx context.Context, method string, params json.RawMessage) (result map[string]any, rerr *rpcError) {
	defer func() {
		if v := recover(); v != nil {
			s.Log.Error("mcp handler panicked", "method", method, "panic", fmt.Sprint(v))
			result, rerr = nil, &rpcError{Code: codeInternal, Message: "internal error"}
		}
	}()
	return s.dispatch(ctx, method, params)
}

func (s *Server) dispatch(ctx context.Context, method string, params json.RawMessage) (map[string]any, *rpcError) {
	switch method {
	case "initialize":
		return s.initialize(params)
	case "ping":
		return map[string]any{}, nil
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

// requestMeta is the _meta of a request in a per-request version.
type requestMeta struct {
	Version      *string         `json:"io.modelcontextprotocol/protocolVersion"`
	Capabilities json.RawMessage `json:"io.modelcontextprotocol/clientCapabilities"`
	ClientInfo   struct {
		Name    string `json:"name"`
		Version string `json:"version"`
	} `json:"io.modelcontextprotocol/clientInfo"`
}

// perRequestMeta returns the request's _meta and whether the request is
// in a per-request version: its _meta names a version, or its method
// exists only there.
func perRequestMeta(method string, params json.RawMessage) (requestMeta, bool) {
	var p struct {
		Meta requestMeta `json:"_meta"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Meta, p.Meta.Version != nil || method == "server/discover"
}

// perRequest serves a request in a per-request version: it stands alone,
// and its result says it is complete and who answered.
func (s *Server) perRequest(ctx context.Context, method string, params json.RawMessage, m requestMeta) (map[string]any, *rpcError) {
	switch {
	case m.Version == nil:
		return nil, &rpcError{Code: codeInvalidParams, Message: "missing _meta " + metaVersion, status: http.StatusBadRequest}
	case !slices.Contains(perRequestVersions, *m.Version):
		return nil, unsupportedVersion(*m.Version)
	case len(m.Capabilities) == 0 || string(m.Capabilities) == "null":
		return nil, &rpcError{Code: codeInvalidParams, Message: "missing _meta " + metaCapabilities, status: http.StatusBadRequest}
	}
	var result map[string]any
	var rerr *rpcError
	switch method {
	case "initialize", "ping":
		rerr = &rpcError{Code: codeNoMethod, Message: "method not found: " + method}
	case "server/discover":
		s.Log.Info("mcp discover", "client", m.ClientInfo.Name, "client_version", m.ClientInfo.Version, "protocol", *m.Version)
		result = s.discover()
	default:
		result, rerr = s.safeDispatch(ctx, method, params)
	}
	if rerr != nil {
		if rerr.Code == codeNoMethod {
			rerr.status = http.StatusNotFound
		}
		return nil, rerr
	}
	switch method {
	case "server/discover", "tools/list", "resources/list", "resources/templates/list":
		// Private: the instructions name the user.
		result["ttlMs"] = listTTL.Milliseconds()
		result["cacheScope"] = "private"
	}
	result["resultType"] = "complete"
	result["_meta"] = map[string]any{"io.modelcontextprotocol/serverInfo": s.info()}
	return result, nil
}

func (s *Server) discover() map[string]any {
	r := map[string]any{"supportedVersions": perRequestVersions, "capabilities": s.capabilities()}
	if s.Instructions != "" {
		r["instructions"] = s.Instructions
	}
	return r
}

func (s *Server) capabilities() map[string]any {
	caps := map[string]any{"tools": map[string]any{}}
	if len(s.Resources) > 0 {
		caps["resources"] = map[string]any{}
	}
	return caps
}

func (s *Server) info() map[string]any {
	return map[string]any{"name": s.Name, "title": s.Title, "version": s.Version}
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

func (s *Server) initialize(params json.RawMessage) (map[string]any, *rpcError) {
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
	version := initializeVersions[0]
	if slices.Contains(initializeVersions, p.ProtocolVersion) {
		version = p.ProtocolVersion
	}
	s.Log.Info("mcp initialize", "client", p.ClientInfo.Name, "client_version", p.ClientInfo.Version,
		"requested", p.ProtocolVersion, "protocol", version)
	return map[string]any{
		"protocolVersion": version,
		"capabilities":    s.capabilities(),
		"serverInfo":      s.info(),
		"instructions":    s.Instructions,
	}, nil
}

// ReadOnly is the annotations of a tool that only reads local data, the
// same on every call.
var ReadOnly = map[string]any{
	"readOnlyHint": true, "destructiveHint": false, "idempotentHint": true, "openWorldHint": false,
}

// Writes is the annotations of a tool that changes data: whether it may
// delete or undo something, whether calling it again with the same
// arguments changes nothing more, and whether it reaches outside sites.
func Writes(destructive, idempotent, openWorld bool) map[string]any {
	return map[string]any{
		"readOnlyHint": false, "destructiveHint": destructive, "idempotentHint": idempotent, "openWorldHint": openWorld,
	}
}

func (s *Server) listTools() map[string]any {
	tools := make([]map[string]any, len(s.Tools))
	for i, t := range s.Tools {
		a := t.Annotations
		if a == nil {
			a = ReadOnly
		}
		tools[i] = map[string]any{
			"name": t.Name, "title": t.Title, "description": t.Description,
			"inputSchema": t.InputSchema, "annotations": a,
		}
	}
	return map[string]any{"tools": tools}
}

func (s *Server) callTool(ctx context.Context, params json.RawMessage) (map[string]any, *rpcError) {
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
	if ctx.Err() != nil {
		// The request's time is up (a batch's later calls): not started.
		return toolResult("not run: the request ran out of time; call it again", true), nil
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
	s.Log.Info("mcp tool call", "tool", p.Name, "ms", time.Since(start).Milliseconds(), "failed", err != nil)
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

func (s *Server) listResources() map[string]any {
	res := make([]map[string]any, len(s.Resources))
	for i, r := range s.Resources {
		res[i] = map[string]any{
			"uri": r.URI, "name": r.Name, "title": r.Title,
			"description": r.Description, "mimeType": r.MIMEType,
		}
	}
	return map[string]any{"resources": res}
}

func (s *Server) readResource(params json.RawMessage) (map[string]any, *rpcError) {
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
