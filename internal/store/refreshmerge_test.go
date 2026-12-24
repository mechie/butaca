package store

import (
	"context"
	"encoding/json"
	"testing"
)

func TestKeepMerge(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ old, fresh, want string }{
		{`{"a":1,"b":"x"}`, `{"a":2,"b":"y"}`, `{"a":2,"b":"y"}`},
		{`{"a":1,"b":"x"}`, `{"a":2}`, `{"a":2,"b":"x"}`},
		{`{"d":"long","c":[1]}`, `{"d":"","c":[]}`, `{"c":[1],"d":"long"}`},
		{`{"m":{"d":"x","v":1}}`, `{"m":{"d":null,"v":2}}`, `{"m":{"d":"x","v":2}}`},
		{`{"runtime":97,"revenue":5}`, `{"runtime":0,"revenue":0}`, `{"runtime":97,"revenue":0}`},
		{`{"runtime":97}`, `{"runtime":98}`, `{"runtime":98}`},
		{`{"a":true}`, `{"a":false}`, `{"a":false}`},
		{`{"a":1}`, ``, `{"a":1}`},
		{``, `{"a":1}`, `{"a":1}`},
		{`{"l":[1,2]}`, `{"l":[3]}`, `{"l":[3]}`},
		{`[{"id":1,"d":"x","p":1}]`, `[{"id":1,"p":2}]`, `[{"id":1,"d":"x","p":2}]`},
		{`{"books":[{"id":1,"d":"x"}]}`, `{"books":[{"id":1,"d":null}]}`, `{"books":[{"id":1,"d":"x"}]}`},
		{`[{"id":1,"d":"x"}]`, `[{"id":2}]`, `[{"id":2}]`},
		{`[{"d":"x"}]`, `[{"p":2}]`, `[{"p":2}]`},
		{`[{"id":null,"d":"x"}]`, `[{"id":null}]`, `[{"id":null}]`},
		{`[{"id":1,"d":"x"},{"id":2}]`, `[{"id":1}]`, `[{"id":1}]`},
		{`[{"id":1,"d":"x"}]`, `[{"id":1},{"id":2}]`, `[{"id":1},{"id":2}]`},
		{`[{"id":1,"d":"x"}]`, `{"id":1}`, `{"id":1}`},
		{``, `{}`, `{}`},
		{``, `null`, `null`},
	} {
		var got, want any
		check(t, json.Unmarshal(keepMerge(json.RawMessage(c.old), json.RawMessage(c.fresh)), &got))
		check(t, json.Unmarshal([]byte(c.want), &want))
		if g, w := must[[]byte](t)(json.Marshal(got)), must[[]byte](t)(json.Marshal(want)); string(g) != string(w) {
			t.Errorf("keepMerge(%s, %s) = %s, want %s", c.old, c.fresh, g, w)
		}
	}
}

// A refresh that comes back with less keeps what the work had.
func TestRefreshKeepsWhatItHad(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	s := newStore(t)
	alex := user(t, s, "alex@example.com")
	a := must[Added](t)(s.AddFromCatalog(ctx, alex, CatalogWork{
		Type: "book", Title: "The Lantern Keeper", OriginalTitle: "El Farer", ReleaseDate: "2019-03",
		Source: "hardcover", ExternalIDs: map[string]any{"hardcover": 7},
		Metadata: json.RawMessage(`{"books":[{"id":7,"description":"A keeper.","pages":300}]}`), Titles: map[string]string{"ca": "El Guardià"},
	}, false))
	check(t, shared(s).RefreshWork(ctx, a.WorkID, CatalogWork{Title: "The Lantern Keeper", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": 7},
		Metadata: json.RawMessage(`{"books":[{"id":7,"description":"","pages":320}]}`), Titles: map[string]string{"ca": ""}}))
	var orig, date, meta, titles string
	check(t, s.DB.QueryRowContext(ctx, `SELECT original_title, release_date, metadata, titles FROM works WHERE id = ?`, a.WorkID).
		Scan(&orig, &date, &meta, &titles))
	if orig != "El Farer" || date != "2019-03" || meta != `{"books":[{"description":"A keeper.","id":7,"pages":320}]}` || titles != `{"ca":"El Guardià"}` {
		t.Errorf("after a thinner refresh: %q %q %s %s", orig, date, meta, titles)
	}
	// A title that became the same as the canonical one goes.
	check(t, shared(s).RefreshWork(ctx, a.WorkID, CatalogWork{Title: "The Lantern Keeper", Source: "hardcover", ExternalIDs: map[string]any{"hardcover": 7},
		Titles: map[string]string{"ca": "The Lantern Keeper"}}))
	check(t, s.DB.QueryRowContext(ctx, `SELECT titles FROM works WHERE id = ?`, a.WorkID).Scan(&titles))
	if titles != `{}` {
		t.Errorf("titles %s", titles)
	}
}

func TestKeepRuntimes(t *testing.T) {
	t.Parallel()
	const old = `{"episodes":[{"episode_number":1,"air_date":"2022-04-01","runtime":59},{"episode_number":2,"runtime":49},{"episode_number":3,"runtime":null}]}`
	for _, c := range []struct{ name, old, fresh, want string }{
		{"none sent", old, `{"episodes":[{"episode_number":1,"air_date":"2022-04-02","runtime":0},{"episode_number":2,"runtime":null},{"episode_number":3,"runtime":null}]}`,
			`{"episodes":[{"air_date":"2022-04-02","episode_number":1,"runtime":59},{"episode_number":2,"runtime":49},{"episode_number":3,"runtime":null}]}`},
		{"new ones sent", old, `{"episodes":[{"episode_number":1,"runtime":61},{"episode_number":3,"runtime":50}]}`,
			`{"episodes":[{"episode_number":1,"runtime":61},{"episode_number":3,"runtime":50}]}`},
		{"an episode never seen", old, `{"episodes":[{"episode_number":4,"runtime":0}]}`, `{"episodes":[{"episode_number":4,"runtime":0}]}`},
		{"no snapshot yet", ``, `{"episodes":[{"episode_number":1,"runtime":0}]}`, `{"episodes":[{"episode_number":1,"runtime":0}]}`},
		{"the season gone", old, `{"episodes":[]}`, `{"episodes":[]}`},
	} {
		if got := string(keepRuntimes(json.RawMessage(c.old), json.RawMessage(c.fresh))); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}
