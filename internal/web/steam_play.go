package web

import (
	"context"
	"errors"
	"net/http"
	"net/url"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// playOffer is Steam play waiting for an answer, as the inbox and the
// game's page show it.
type playOffer struct {
	store.PlayOffer
	Title, Cover  string
	Backlog       bool
	Since, Played fuzzy.Date // in the user's zone
	Stopped       fuzzy.Date // when Pass was paused, if known
	Where         string     // what Pass is played on, when it isn't Steam
}

func (s *server) playOfferOf(r *http.Request, o store.PlayOffer, e store.Entry) playOffer {
	v := playOffer{PlayOffer: o, Title: e.Work.Shown(), Cover: e.Work.CoverPath, Backlog: e.InBacklog,
		Since: s.localDay(r, o.Since), Played: s.localDay(r, o.LastPlayed), Stopped: s.localDay(r, o.Stopped)}
	if o.Kind == store.PlayElsewhere {
		v.Where = playedOn(reqCtx(r.Context()).printer, o.Pass)
	}
	return v
}

// playedOn names where a playthrough is played: its service, or its
// platform for one no service says more about.
func playedOn(p *i18n.Printer, pass store.Pass) string {
	if pass.Platform != "" && (pass.Service == "physical" || pass.Service == "other") {
		return pass.Platform
	}
	return serviceName(p, pass.Service)
}

func (s *server) playOffers(r *http.Request) ([]playOffer, error) {
	ctx, u := r.Context(), userID(r)
	offers, err := s.store.SteamPlayOffers(ctx, u)
	if err != nil {
		return nil, err
	}
	out := make([]playOffer, len(offers))
	for i, o := range offers {
		e, err := s.store.Entry(ctx, u, o.EntryID)
		if err != nil {
			return nil, err
		}
		out[i] = s.playOfferOf(r, o, e)
	}
	return out, nil
}

// playChoice is a playthrough in progress that waiting play could go to.
type playChoice struct {
	store.Pass
	With float64 // its hours with the play
	Last bool    // play went to it last time
}

type playChooserData struct {
	Entry   store.Entry
	Offer   playOffer
	Choices []playChoice
	Hours   float64 // a new playthrough's
	Show    string  // the inbox tab it was opened from
	Back    string
}

// playBack is where an answer goes back to: the inbox tab it came from, or
// the game's page.
func (s *server) playBack(v url.Values, entryID int64) string {
	if show := v.Get("show"); show != "" {
		return inboxURL(inboxFilter(show))
	}
	return s.entryURL(entryID)
}

// playChoose asks which of several playthroughs in progress was played.
func (s *server) playChoose(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	back := s.playBack(r.URL.Query(), id)
	o, waits, err := s.store.SteamPlayOffer(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if !waits || o.Kind != store.PlayChoose {
		seeOther(w, r, back)
		return
	}
	d := playChooserData{Entry: e, Offer: s.playOfferOf(r, o, e), Hours: o.WithPlay(store.Pass{}), Back: back}
	if show := r.URL.Query().Get("show"); show != "" {
		d.Show = inboxFilter(show)
	}
	for _, p := range o.Open {
		d.Choices = append(d.Choices, playChoice{Pass: p, With: o.WithPlay(p), Last: p.ID == o.LastTo})
	}
	s.renderPage(w, r, http.StatusOK, "play_choose", &page{Title: "play.which", Data: d})
}

// playAnswer says where a game's waiting Steam play goes: to one of its
// playthroughs, put back in progress or not, to a new one, or nowhere.
func (s *server) playAnswer(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	u := userID(r)
	msg, answer := "toast.play_added", func(pass int64, resume bool) func(ctx context.Context) error {
		return func(ctx context.Context) error { return s.store.AddSteamPlay(ctx, u, id, pass, resume) }
	}
	var do func(ctx context.Context) error
	if pass := s.formID(r.PostForm, "resume"); pass != 0 {
		do = answer(pass, true)
	} else if pass := s.formID(r.PostForm, "to"); pass != 0 {
		do = answer(pass, false)
	} else if to := r.PostForm.Get("to"); to == "new" {
		msg, do = "toast.play_new", func(ctx context.Context) error { return s.newPlaythrough(ctx, r, id) }
	} else if to == "skip" {
		msg, do = "toast.play_skipped", func(ctx context.Context) error { return s.store.SkipSteamPlay(ctx, u, id) }
	} else {
		s.notFound(w, r)
		return
	}
	// Answered already, on the other page or another device: nothing to do.
	if err := s.withUndo(w, r, id, msg, do); err != nil && !errors.Is(err, store.ErrNoPlay) {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, s.playBack(r.PostForm, id))
}

func (s *server) newPlaythrough(ctx context.Context, r *http.Request, entryID int64) error {
	o, _, err := s.store.SteamPlayOffer(ctx, userID(r), entryID)
	if err != nil {
		return err
	}
	_, err = s.store.NewSteamPlaythrough(ctx, userID(r), entryID, s.localDay(r, o.First))
	return err
}
