package store

import (
	"bytes"
	"encoding/json"
	"slices"
)

// keepMerge lays a fresh provider snapshot over the stored one: what the
// provider sent with content wins, and what it left out or sent empty
// (null, "", [], {}) keeps the stored value, object by object. Of a list,
// only one that is the same single item in both is merged. A refresh
// never leaves a work with less than it had (decision "A refresh keeps
// what the provider stops sending").
func keepMerge(old, fresh json.RawMessage) json.RawMessage {
	if emptyJSON(fresh) && len(old) > 0 {
		return old
	}
	if len(old) == 0 {
		return fresh
	}
	var ol, fl []json.RawMessage
	if json.Unmarshal(old, &ol) == nil && json.Unmarshal(fresh, &fl) == nil {
		if len(ol) != 1 || len(fl) != 1 || itemID(ol[0]) == "" || itemID(ol[0]) != itemID(fl[0]) {
			return fresh
		}
		return slices.Concat(json.RawMessage("["), keepMerge(ol[0], fl[0]), json.RawMessage("]"))
	}
	var o, f map[string]json.RawMessage
	if json.Unmarshal(old, &o) != nil || json.Unmarshal(fresh, &f) != nil {
		return fresh
	}
	for k, ov := range o {
		fv := f[k]
		if k == "runtime" && string(fv) == "0" { // unknown, from TMDB
			fv = nil
		}
		f[k] = keepMerge(ov, fv)
	}
	b, err := json.Marshal(f)
	if err != nil {
		return fresh
	}
	return b
}

// itemID is the id of an object in a provider's list, as it's written, ""
// if it has none.
func itemID(v json.RawMessage) string {
	var item struct {
		ID json.RawMessage `json:"id"`
	}
	if json.Unmarshal(v, &item) != nil || emptyJSON(item.ID) {
		return ""
	}
	return string(item.ID)
}

// keepRuntimes is a TMDB season's episodes as just fetched, those that
// came without a runtime keeping the one they had.
func keepRuntimes(old, fresh json.RawMessage) json.RawMessage {
	type episodes struct {
		Episodes []map[string]any `json:"episodes"`
	}
	var o, f episodes
	if json.Unmarshal(old, &o) != nil || json.Unmarshal(fresh, &f) != nil {
		return fresh
	}
	runtimes := map[any]any{}
	for _, e := range o.Episodes {
		runtimes[e["episode_number"]] = e["runtime"]
	}
	kept := false
	for _, e := range f.Episodes {
		if e["runtime"] != nil && e["runtime"] != 0.0 {
			continue
		}
		if was := runtimes[e["episode_number"]]; was != nil {
			e["runtime"], kept = was, true
		}
	}
	if !kept {
		return fresh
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
