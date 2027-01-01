package store

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestAddRecommendationSeveralAtOnce(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u := user(t, s, "alex@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	check(t, s.AddRecommendation(ctx, u, e, "Sam, Jo", "a podcast", "", ""))
	check(t, s.AddRecommendation(ctx, u, e, "sam", "A PODCAST", "", ""))
	recs := must[[]Recommendation](t)(s.Recommendations(ctx, u, e))
	var names, texts []string
	for _, r := range recs {
		names = append(names, r.PersonName)
		texts = append(texts, r.FreeText)
	}
	if len(recs) != 3 || names[0] != "Sam" || names[1] != "Jo" || texts[2] != "a podcast" {
		t.Errorf("recommendations %q %q", names, texts)
	}
}

// People already known recommend an entry by ID: each once, and nobody is
// made anew or taken from another user.
func TestAddRecommenders(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	sam, jo := must[int64](t)(s.AddPerson(ctx, u, "Sam")), must[int64](t)(s.AddPerson(ctx, u, "Jo and Kim"))
	if already := must[[]string](t)(s.AddRecommenders(ctx, u, e, []int64{sam}, "see it big", "2024")); len(already) != 0 {
		t.Errorf("first time, already %q", already)
	}
	if already := must[[]string](t)(s.AddRecommenders(ctx, u, e, []int64{jo, sam}, strings.Repeat("é", MaxNotes), "")); !slices.Equal(already, []string{"Sam"}) {
		t.Errorf("again, already %q", already)
	}

	gone := must[int64](t)(s.AddPerson(ctx, u, "Riley"))
	check(t, s.TrashPerson(ctx, u, gone))
	theirs := must[int64](t)(s.AddPerson(ctx, robin, "Kai"))
	for name, id := range map[string]int64{"trashed": gone, "another user's": theirs, "nobody": 9999} {
		if _, err := s.AddRecommenders(ctx, u, e, []int64{id}, "", ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := s.AddRecommenders(ctx, robin, e, []int64{theirs}, "", ""); !errors.Is(err, ErrNotFound) {
		t.Errorf("on another user's entry: %v", err)
	}
	if _, err := s.AddRecommenders(ctx, u, e, nil, "", ""); !isInvalid(err, "recommender") {
		t.Errorf("nobody named: %v", err)
	}
	if _, err := s.AddRecommenders(ctx, u, e, []int64{sam}, strings.Repeat("é", MaxNotes+1), ""); !isInvalid(err, "note") {
		t.Errorf("a note too long: %v", err)
	}

	recs := must[[]Recommendation](t)(s.Recommendations(ctx, u, e))
	if len(recs) != 2 || recs[0].PersonID != sam || recs[0].Note != "see it big" || recs[0].Date != "2024" || recs[1].PersonID != jo || recs[1].Date != "" {
		t.Errorf("recommendations: %+v", recs)
	}
	if people := must[[]PersonSummary](t)(s.People(ctx, u)); len(people) != 2 {
		t.Errorf("people: %+v", people)
	}
}

// A pass's companions given by ID are people already there, never made;
// with names, both.
func TestCompanionIDs(t *testing.T) {
	t.Parallel()
	s := newStore(t)
	ctx := t.Context()
	u, robin := user(t, s, "alex@example.com"), user(t, s, "robin@example.com")
	e := must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "movie", Title: "Northbound"}))
	sam, jo, theirs := must[int64](t)(s.AddPerson(ctx, u, "Sam")), must[int64](t)(s.AddPerson(ctx, u, "Jo")), must[int64](t)(s.AddPerson(ctx, robin, "Kai"))
	gone := must[int64](t)(s.AddPerson(ctx, u, "Riley"))
	check(t, s.TrashPerson(ctx, u, gone))
	for _, id := range []int64{theirs, gone, 9999} {
		if _, err := s.AddPass(ctx, u, e, PassInput{Status: "done", CompanionIDs: []int64{sam, id}}); !errors.Is(err, ErrNotFound) {
			t.Errorf("with person %d: %v", id, err)
		}
	}
	pass := must[int64](t)(s.AddPass(ctx, u, e, PassInput{Status: "done", Companions: []string{"Sam"}, CompanionIDs: []int64{jo, sam, jo}}))
	with := func(want ...string) {
		t.Helper()
		var got []string
		for _, c := range must[Pass](t)(s.Pass(ctx, u, pass)).Companions {
			got = append(got, c.Name)
		}
		if !slices.Equal(got, want) {
			t.Errorf("with %q, want %q", got, want)
		}
	}
	with("Jo", "Sam")
	check(t, s.UpdatePass(ctx, u, pass, PassInput{Status: "done", CompanionIDs: []int64{sam}}))
	with("Sam")
	check(t, s.UpdatePass(ctx, u, pass, PassInput{Status: "done", CompanionIDs: []int64{jo}, KeepCompanions: true}))
	with("Sam")
}
