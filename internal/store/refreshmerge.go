package store

import (
	"bytes"
	"encoding/json"
)

// keepMerge lays a fresh provider snapshot over the stored one: what the
// provider sent with content wins, and what it left out or sent empty
// (null, "", [], {}) keeps the stored value, object by object. A refresh
// never leaves a work with less than it had (decision "A refresh keeps
// what the provider stops sending").
func keepMerge(old, fresh json.RawMessage) json.RawMessage {
	if emptyJSON(fresh) && len(old) > 0 {
		return old
	}
	if len(old) == 0 {
		return fresh
	}
	var o, f map[string]json.RawMessage
	if json.Unmarshal(old, &o) != nil || json.Unmarshal(fresh, &f) != nil {
		return fresh
	}
	for k, ov := range o {
		fv, ok := f[k]
		if !ok || emptyJSON(fv) {
			f[k] = ov
			continue
		}
		f[k] = keepMerge(ov, fv)
	}
	b, err := json.Marshal(f)
	if err != nil {
		return fresh
	}
	return b
}

func emptyJSON(v json.RawMessage) bool {
	switch string(bytes.TrimSpace(v)) {
	case "", "null", `""`, "[]", "{}":
		return true
	}
	return false
}
