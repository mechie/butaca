package store

import (
	"github.com/mechie/butaca/internal/fuzzy"
	"slices"
	"testing"
)

func TestLibraryYearRanges(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	sam := must[int64](t)(s.AddPerson(ctx, u, "Sam"))
	for _, c := range []struct{ title, year string }{{"Old Tale", "2020"}, {"Middle Tale", "2022"}, {"New Tale", "2024"}} {
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: c.title}))
		must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: fuzzy.Date(c.year), Finished: fuzzy.Date(c.year), Companions: []string{"Sam"}}))
	}
	// One pass with Sam and one without, in different years.
	for _, c := range []struct{ title, with, without string }{{"Split A", "2020", "2024"}, {"Split B", "2024", "2020"}} {
		e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "book", Title: c.title}))
		must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: fuzzy.Date(c.with), Finished: fuzzy.Date(c.with), Companions: []string{"Sam"}}))
		must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Started: fuzzy.Date(c.without), Finished: fuzzy.Date(c.without)}))
	}
	for _, c := range []struct {
		name string
		f    Filter
		want []string
	}{
		{"consumed from", Filter{YearFrom: 2022}, []string{"Middle Tale", "New Tale", "Split A", "Split B"}},
		{"consumed to", Filter{YearTo: 2022}, []string{"Middle Tale", "Old Tale", "Split A", "Split B"}},
		{"finished from", Filter{FinishedFrom: 2022}, []string{"Middle Tale", "New Tale", "Split A", "Split B"}},
		{"finished to", Filter{FinishedTo: 2022}, []string{"Middle Tale", "Old Tale", "Split A", "Split B"}},
		{"with Sam", Filter{Companion: sam}, []string{"Middle Tale", "New Tale", "Old Tale", "Split A", "Split B"}},
		{"with Sam from", Filter{Companion: sam, YearFrom: 2022}, []string{"Middle Tale", "New Tale", "Split B"}},
		{"with Sam to", Filter{Companion: sam, YearTo: 2022}, []string{"Middle Tale", "Old Tale", "Split A"}},
		{"with Sam between", Filter{Companion: sam, YearFrom: 2022, YearTo: 2022}, []string{"Middle Tale"}},
	} {
		f := c.f
		f.Sort = "title"
		if got := rowTitles(must[[]Row](t)(s.Library(ctx, u, f))); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
