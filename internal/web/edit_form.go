package web

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"
)

// Every form over existing data carries, in its hidden field was, the
// values it was filled with. merged tells by them what the user changed,
// so that saving a form left open keeps what changed elsewhere meanwhile.
const wasField = "was"

// editFields are an edit form's fields, each the inputs that make it up.
type editFields [][]string

var (
	passFields = editFields{{"season"}, {"status"}, {"ongoing"}, {"started_y", "started_m", "started_d"},
		{"finished_y", "finished_m", "finished_d"}, {"score"}, {"companions"}, {"completion"}, {"format", "format_new"},
		{"platform"}, {"hours"}, {"venue"}, {"city"}, {"performers"}, {"progress"}, {"is_repeat"}, {"notes"}}
	finishFields = editFields{{"score"}, {"with"}, {"completion"}, {"format", "format_new"}, {"hours"}, {"notes"}}
	entryFields  = editFields{{"title"}, {"original_title"}, {"type"}, {"release_y", "release_m", "release_d"},
		{"genre"}, {"score"}, {"notes"}}
	personFields     = editFields{{"name"}, {"aliases"}, {"notes"}}
	collectionFields = editFields{{"name"}, {"kind"}, {"notes"}}
)

// checkboxes send nothing when off; any other field that isn't sent
// wasn't on the form.
var checkboxes = []string{"ongoing", "is_repeat", "genre"}

// nameLists hold names between commas, which app.js's chips space their
// own way.
var nameLists = []string{"companions", "with", "aliases"}

// filled is a form showing now, the record's values, with them in was.
func filled(now url.Values) url.Values {
	f := url.Values{}
	for k, v := range now {
		f[k] = v
	}
	b, _ := json.Marshal(now) // strings always marshal
	f.Set(wasField, string(b))
	return f
}

// merged is the form sent, with the fields the user left alone as the
// record has them now: what saving stores and what a refused form shows.
// A form without was is taken as it stands.
func (fields editFields) merged(sent, now url.Values) url.Values {
	f := filled(now)
	is := f.Get(wasField)
	for k, v := range sent {
		f[k] = v
	}
	f.Set(wasField, is)

	var was url.Values
	carried := json.Unmarshal([]byte(sent.Get(wasField)), &was) == nil && was != nil
	for _, field := range fields {
		keep := carried && !edited(sent, was, field)
		for _, name := range field {
			switch {
			case keep && now.Has(name):
				f[name] = now[name]
			case keep, !sent.Has(name):
				f.Del(name)
			}
		}
	}
	return f
}

func edited(sent, was url.Values, field []string) bool {
	if !slices.ContainsFunc(field, sent.Has) && !slices.Contains(checkboxes, field[0]) {
		return false
	}
	return slices.ContainsFunc(field, func(name string) bool {
		return !slices.Equal(plain(name, sent[name]), plain(name, was[name]))
	})
}

// plain is a field's values without what a browser or app.js changes on
// its own: line ends, the space around, the order of checkboxes.
func plain(name string, vals []string) []string {
	var out []string
	for _, v := range vals {
		v = strings.TrimSpace(strings.ReplaceAll(v, "\r\n", "\n"))
		if slices.Contains(nameLists, name) {
			v = strings.Join(splitList(v), ",")
		}
		if v != "" {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}
