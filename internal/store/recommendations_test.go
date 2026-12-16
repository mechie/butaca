package store

import "testing"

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
