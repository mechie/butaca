package mcp

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"
)

// ServeHTTP answers one Streamable HTTP request (MCP 2025-03-26 and
// later), statelessly: every POST carries one JSON-RPC message (or, before
// 2026-07-28, a batch) and gets a JSON answer, or 202 for notifications.
// The server never assigns an Mcp-Session-Id and offers no SSE stream (GET
// is 405): its tools are quick and it never writes to the client
// unprompted.
//
// Authentication, Origin checks and rate limits are the caller's.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		httpError(w, http.StatusUnsupportedMediaType, codeInvalidRequest, "want Content-Type: application/json")
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxLine))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			httpError(w, http.StatusRequestEntityTooLarge, codeParse, "message too large")
			return
		}
		httpError(w, http.StatusBadRequest, codeParse, "unreadable body")
		return
	}
	if len(bytes.TrimSpace(body)) == 0 {
		httpError(w, http.StatusBadRequest, codeInvalidRequest, "empty body")
		return
	}
	if id, rerr := checkHeaders(r.Header, body); rerr != nil {
		writeJSON(w, rerr.status, &response{JSONRPC: "2.0", ID: id, Error: rerr})
		return
	}
	out := s.handleLine(r.Context(), body)
	if out == nil {
		// Only notifications or responses: accepted, nothing to say.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	status := http.StatusOK
	if resp, ok := out.(*response); ok && resp.Error != nil {
		switch {
		case resp.Error.status != 0:
			status = resp.Error.status
		case bytes.Equal(resp.ID, nullID):
			// Not a JSON-RPC message the server could accept.
			status = http.StatusBadRequest
		}
	}
	writeJSON(w, status, out)
}

// checkHeaders refuses a request whose MCP-Protocol-Version is unknown or,
// in a per-request version, whose standard headers are missing or differ
// from its body. It returns the ID to answer with and the error.
func checkHeaders(h http.Header, body []byte) (json.RawMessage, *rpcError) {
	version := h.Get("MCP-Protocol-Version")
	if version != "" && !slices.Contains(ProtocolVersions, version) {
		return nullID, unsupportedVersion(version)
	}
	headerPerRequest := slices.Contains(perRequestVersions, version)
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		if headerPerRequest && bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
			return nullID, &rpcError{Code: codeInvalidRequest, Message: "no batches in " + version, status: http.StatusBadRequest}
		}
		return nil, nil // handleLine answers what isn't one message
	}
	meta, perRequest := perRequestMeta(req.Method, req.Params)
	if req.ID == nil || !(perRequest || headerPerRequest) {
		// Notifications have no header rules in 2026-07-28.
		return nil, nil
	}
	id := req.ID
	if !validID(id) {
		id = nullID
	}
	if meta.Version == nil {
		return id, &rpcError{Code: codeInvalidParams, Message: "missing _meta " + metaVersion, status: http.StatusBadRequest}
	}
	mismatch := func(header string) *rpcError {
		return &rpcError{Code: codeHeaderMismatch, Message: "header mismatch: " + header + " is missing or differs from the body",
			status: http.StatusBadRequest}
	}
	if version != *meta.Version {
		return id, mismatch("MCP-Protocol-Version")
	}
	if v, ok := headerValue(h, "Mcp-Method"); !ok || v != req.Method {
		return id, mismatch("Mcp-Method")
	}
	var named struct {
		Name string `json:"name"`
		URI  string `json:"uri"`
	}
	_ = json.Unmarshal(req.Params, &named)
	name, hasName := named.Name, req.Method == "tools/call"
	if req.Method == "resources/read" {
		name, hasName = named.URI, true
	}
	if v, ok := headerValue(h, "Mcp-Name"); hasName && (!ok || v != name) {
		return id, mismatch("Mcp-Name")
	}
	return nil, nil
}

// headerValue reads a header that may be in the spec's base64 form,
// =?base64?…?=, used for values that aren't plain ASCII.
func headerValue(h http.Header, name string) (string, bool) {
	vs := h.Values(name)
	if len(vs) != 1 {
		return "", false
	}
	v := vs[0]
	if b64, ok := strings.CutPrefix(v, "=?base64?"); ok {
		if b64, ok = strings.CutSuffix(b64, "?="); ok {
			b, err := base64.StdEncoding.DecodeString(b64)
			return string(b), err == nil
		}
	}
	return v, true
}

func httpError(w http.ResponseWriter, status, code int, msg string) {
	writeJSON(w, status, errorResponse(nullID, code, msg))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		http.Error(w, "internal error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	w.Write(buf.Bytes())
}
