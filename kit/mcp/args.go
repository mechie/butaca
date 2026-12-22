package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
)

// Schema is the JSON Schema of a tool's arguments: an object with these
// properties and no others.
func Schema(props map[string]any, required ...string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// DecodeArgs reads a tool's arguments, refusing unknown ones so a typo
// isn't silently ignored.
func DecodeArgs(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}
