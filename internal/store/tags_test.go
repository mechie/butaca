package store

import "testing"

func TestAddTagReusesTheTagOfThatName(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	a := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	b := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Paper Moons"}))
	check(t, s.AddTag(ctx, u, a, "Rainy  day"))
	check(t, s.AddTag(ctx, u, b, "rainy day"))
	if tags := must[[]Tag](t)(s.Tags(ctx, u)); len(tags) != 1 || tags[0].Name != "Rainy day" {
		t.Errorf("tags %+v", tags)
	}
	for _, e := range []int64{a, b} {
		if got := must[[]Tag](t)(s.EntryTags(ctx, u, e)); len(got) != 1 || got[0].Name != "Rainy day" {
			t.Errorf("entry %d tags %+v", e, got)
		}
	}
}
