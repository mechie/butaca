package mcp

import (
	"encoding/json"
	"testing"
)

func TestArgs(t *testing.T) {
	t.Parallel()
	for want, got := range map[string]map[string]any{
		`{"additionalProperties":false,"properties":{},"type":"object"}`:                                       Schema(nil),
		`{"additionalProperties":false,"properties":{"a":{"type":"string"}},"required":["a"],"type":"object"}`: Schema(map[string]any{"a": map[string]any{"type": "string"}}, "a"),
	} {
		if b, err := json.Marshal(got); err != nil || string(b) != want {
			t.Errorf("schema %s (%v), want %s", b, err, want)
		}
	}
	var a struct {
		S string `json:"s"`
	}
	if err := DecodeArgs(json.RawMessage(`{"s":"x"}`), &a); err != nil || a.S != "x" {
		t.Errorf("%+v %v", a, err)
	}
	if err := DecodeArgs(json.RawMessage(`{"t":"x"}`), &a); err == nil || err.Error() != `invalid arguments: json: unknown field "t"` {
		t.Errorf("unknown argument: %v", err)
	}
}
