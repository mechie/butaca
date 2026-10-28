package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"slices"
)

// ServeHTTP answers one Streamable HTTP request (MCP 2025-03-26 and
// later), statelessly: every POST carries one JSON-RPC message (or batch)
// and gets a JSON answer, or 202 for notifications. The server never
// assigns an Mcp-Session-Id and offers no SSE stream (GET is 405): its
// tools are quick and it never writes to the client unprompted.
//
// Authentication, Origin checks and rate limits are the caller's.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if v := r.Header.Get("MCP-Protocol-Version"); v != "" && !slices.Contains(ProtocolVersions, v) {
		httpError(w, http.StatusBadRequest, codeInvalidRequest, "unsupported MCP-Protocol-Version")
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
	out := s.handleLine(r.Context(), body)
	if out == nil {
		// Only notifications or responses: accepted, nothing to say.
		w.WriteHeader(http.StatusAccepted)
		return
	}
	status := http.StatusOK
	if resp, ok := out.(*response); ok && resp.Error != nil && bytes.Equal(resp.ID, nullID) {
		// Not a JSON-RPC message the server could accept.
		status = http.StatusBadRequest
	}
	writeJSON(w, status, out)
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
