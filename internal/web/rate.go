package web

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"

	"github.com/mechie/butaca/internal/store"
)

// rateFilter reads quick-rating mode's filters from a query string or
// form. "Unscored only" is on unless the last unscored value is 0 (the
// rescore link's, kept by the filter form as a hidden field).
func rateFilter(v url.Values) store.RateFilter {
	f := store.RateFilter{Type: v.Get("type"), Year: formInt(v, "year"), Unscored: true}
	if !inList(f.Type, store.WorkTypes) {
		f.Type = ""
	}
	if f.Year < 1000 || f.Year > 2999 {
		f.Year = 0
	}
	if u := v["unscored"]; len(u) > 0 && u[len(u)-1] == "0" {
		f.Unscored = false
	}
	f.After, _ = store.ParseRateKey(v.Get("after"))
	return f
}

// rateQuery is the filter (cursor aside) as a query string, defaults
// left out.
func rateQuery(f store.RateFilter) url.Values {
	q := url.Values{}
	if f.Type != "" {
		q.Set("type", f.Type)
	}
	if f.Year != 0 {
		q.Set("year", strconv.Itoa(f.Year))
	}
	if !f.Unscored {
		q.Set("unscored", "0")
	}
	return q
}

// rateURL is the quick-rating page for f, after the card with key after
// (empty: from the start), confirming the card saved if set.
func rateURL(f store.RateFilter, after, saved string) string {
	q := rateQuery(f)
	if after != "" {
		q.Set("after", after)
	}
	if saved != "" {
		q.Set("saved", saved)
	}
	if len(q) == 0 {
		return "/rate"
	}
	return "/rate?" + q.Encode()
}

// rate is quick-rating mode: one card at a time, newest first.
func (s *server) rate(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	q := r.URL.Query()
	f := rateFilter(q)
	queue, err := s.store.RateQueue(ctx, u, f)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	years, err := s.store.Years(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data := map[string]any{
		"Queue": queue, "Filter": f, "Types": store.WorkTypes, "Years": years, "Completions": store.Completions,
		"Fields": rateQuery(f), "Again": rateURL(f, "", ""),
	}
	// Going over what already has a score is for when scores need
	// another look; it's offered where the unscored ones run out.
	other := f
	other.Unscored = !f.Unscored
	if f.Unscored {
		data["Rescore"] = rateURL(other, "", "")
	} else {
		data["UnscoredOnly"] = rateURL(other, "", "")
	}
	// A book's format chips: the usual ones, and whatever was typed.
	if c := queue.Card; c != nil && c.Asks() == "format" {
		var typed []string
		if c.Format != "" {
			typed = []string{c.Format}
		}
		data["Formats"] = suggestions(defaultFormats[c.Type], typed)
	}
	// The card just scored, so a mis-tap can be put right.
	if k, ok := store.ParseRateKey(q.Get("saved")); ok {
		if c, err := s.store.RateCard(ctx, u, k.Kind, k.ID); err == nil {
			data["Saved"] = c
		}
	}
	s.render(w, r, http.StatusOK, "rate", "more", "rate.title", data)
}

// rateSave saves a card and moves on to the next one: its score, or
// none when skipped, and what else the card asks (RateCard.Asks) either
// way, so a skipped game still keeps its completion.
func (s *server) rateSave(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	f := rateFilter(r.PostForm)
	k, ok := store.ParseRateKey(r.PostFormValue("card"))
	if !ok {
		s.notFound(w, r)
		return
	}
	c, err := s.store.RateCard(ctx, u, k.Kind, k.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	invalid := func(msg string) {
		s.render(w, r, http.StatusUnprocessableEntity, "message", "more", "rate.title",
			map[string]any{"Message": msg, "Back": rateURL(f, "", "")})
	}
	skip := r.PostFormValue("skip") != ""
	score := 0
	if !skip {
		if score = formInt(r.PostForm, "score"); score < 1 || score > 10 {
			invalid("error.score")
			return
		}
	}
	var completion, format string
	switch c.Asks() {
	case "completion":
		completion = r.PostFormValue("completion")
	case "format":
		format = r.PostFormValue("format")
	}
	switch {
	case k.IsPass():
		err = s.store.RatePass(ctx, u, k.ID, score, completion, format)
	case score > 0:
		err = s.store.SetEntryScore(ctx, u, k.ID, score)
	}
	if v := (*store.ValidationError)(nil); errors.As(err, &v) {
		invalid(v.Msg)
		return
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	saved := k.String()
	if skip {
		saved = ""
	}
	seeOther(w, r, rateURL(f, k.String(), saved))
}
