package web

import (
	"cmp"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
)

// rateFilter reads quick-rating mode's filters from a query string or
// form. Its unscored is 1 for all without a score, 0 for scored ones
// too, else only what's left to rate.
func (s *server) rateFilter(v url.Values) store.RateFilter {
	f := store.RateFilter{Type: v.Get("type"), Year: formInt(v, "year"), Scores: store.PendingRating}
	if !slices.Contains(store.WorkTypes, f.Type) {
		f.Type = ""
	}
	if f.Year < 1000 || f.Year > 2999 {
		f.Year = 0
	}
	switch v.Get("unscored") {
	case "1":
		f.Scores = store.Unscored
	case "0":
		f.Scores = ""
	}
	f.After, _ = s.parseRateKey(v.Get("after"))
	return f
}

// rateKey is a card's key as it travels in forms and URLs: the store's
// (RateKey.String), with the row ID in its opaque form (internal/pid).
func rateKey(ids *pid.Codec, k store.RateKey) string {
	if k.ID == 0 {
		return ""
	}
	return string(k.Date) + "_" + k.Kind + ids.Encode(k.ID)
}

// parseRateKey reads a key written by rateKey, and nothing else: one
// spelling per card.
func (s *server) parseRateKey(v string) (store.RateKey, bool) {
	if len(v) < pid.Len {
		return store.RateKey{}, false
	}
	date, kind, ok := strings.Cut(v[:len(v)-pid.Len], "_")
	if !ok || (kind != "p" && kind != "e") {
		return store.RateKey{}, false
	}
	id, ok := s.IDs.Decode(v[len(v)-pid.Len:])
	if !ok {
		return store.RateKey{}, false
	}
	return store.ParseRateKey(date + "_" + kind + strconv.FormatInt(id, 10))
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
	switch f.Scores {
	case store.Unscored:
		q.Set("unscored", "1")
	case "":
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

// rateData is the rating queue: the card up next, the filter, and the
// card just Saved to put right. Rescore links to rating scored ones again.
type rateData struct {
	Queue                store.RateQueue
	Filter               store.RateFilter
	Types                []string
	Years                []int
	Completions, Formats []string
	Fields               url.Values
	Again, Rescore       string
	Saved                *store.RateCard
}

// rate is quick-rating mode: one card at a time, newest first.
func (s *server) rate(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	q := r.URL.Query()
	data, err := s.ratePage(r, s.rateFilter(q), nil)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	// The card just scored, so a mis-tap can be put right.
	if k, ok := s.parseRateKey(q.Get("saved")); ok {
		if c, err := s.store.RateCard(ctx, u, k.Kind, k.ID); err == nil {
			data.Saved = &c
		}
	}
	s.render(w, r, http.StatusOK, "rate", "more", "rate.title", data)
}

// ratePage is the rating queue for f, showing card (nil: the next one).
func (s *server) ratePage(r *http.Request, f store.RateFilter, card *store.RateCard) (rateData, error) {
	ctx, u := r.Context(), userID(r)
	queue, err := s.store.RateQueue(ctx, u, f)
	if err != nil {
		return rateData{}, err
	}
	if card != nil {
		queue.Card = card
	}
	years, err := s.store.Years(ctx, u)
	if err != nil {
		return rateData{}, err
	}
	data := rateData{
		Queue: queue, Filter: f, Types: store.WorkTypes, Years: years, Completions: store.Completions,
		Fields: rateQuery(f), Again: rateURL(f, "", ""),
	}
	// Going over what already has a score is for when scores need
	// another look; it's offered where the ones without run out.
	if f.Scores != "" {
		other := f
		other.Scores = ""
		data.Rescore = rateURL(other, "", "")
	}
	// A book's format chips: the usual ones, and whatever was typed.
	if c := queue.Card; c != nil && c.Asks() == "format" {
		var typed []string
		if c.Format != "" {
			typed = []string{c.Format}
		}
		data.Formats = suggestions(defaultFormats[c.Type], typed)
	}
	return data, nil
}

// rateSave saves a card and moves on to the next one: its rating, or
// none when skipped, and what else the card asks (RateCard.Asks) either
// way, so a skipped game still keeps its completion.
func (s *server) rateSave(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	f := s.rateFilter(r.PostForm)
	k, ok := s.parseRateKey(r.PostFormValue("card"))
	if !ok {
		s.notFound(w, r)
		return
	}
	c, err := s.store.RateCard(ctx, u, k.Kind, k.ID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var completion, format string
	switch c.Asks() {
	case "completion":
		completion = r.PostFormValue("completion")
	case "format":
		format = r.PostFormValue("format")
	}
	skip := r.PostFormValue("skip") != ""
	var rating store.Rating
	if !skip {
		if rating = formRating(r.PostForm, "score"); rating == (store.Rating{}) {
			err = &store.ValidationError{Field: "score", Msg: "error.score"}
		}
	}
	switch {
	case err != nil:
	case k.IsPass():
		err = s.store.RatePass(ctx, u, k.ID, rating, completion, format)
	case !skip:
		err = s.store.RateEntry(ctx, u, k.ID, rating)
	}
	if err != nil {
		// The card again, as it was sent.
		c.Completion = cmp.Or(completion, c.Completion)
		c.Format = cmp.Or(format, c.Format)
		data, derr := s.ratePage(r, f, &c)
		if derr != nil {
			s.fail(w, r, derr)
			return
		}
		s.formError(w, r, err, "rate", &page{Nav: "more", Title: "rate.title", Data: data})
		return
	}
	saved := rateKey(s.IDs, k)
	if skip {
		saved = ""
	}
	seeOther(w, r, rateURL(f, rateKey(s.IDs, k), saved))
}
