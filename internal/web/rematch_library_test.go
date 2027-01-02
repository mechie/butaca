package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"testing"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// anySource has every work asked for, of its types, by the title "Tidewater".
type anySource struct{ listSource }

func (a *anySource) Fetch(_ context.Context, typ, id string) (*provider.Work, error) {
	return &provider.Work{Candidate: provider.Candidate{Source: a.id, ID: id, Type: typ, Title: "Tidewater"}, ExternalIDs: map[string]any{a.id: id}}, nil
}

// A title picked that the user has already, of any type, from a provider or
// by hand, opens the page that merges the two: nothing has changed until
// that's sent.
func TestRematchInLibrary(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	var sources []provider.Source
	ids := map[string]string{"movie": "tmdb", "book": "hardcover", "comic": "comicvine", "podcast": "podcastindex", "board_game": "bgg", "game": "igdb"}
	for typ, id := range ids {
		sources = append(sources, &anySource{listSource{id: id, types: []string{typ}, cands: []provider.Candidate{{Source: id, ID: "2", Type: typ, Title: "Tidewater"}}}})
	}
	r.client = newApp(t, r.st.DB, withSources(sources...))
	r.lang = "en"
	for typ, src := range ids {
		had := r.from(src, 2, typ, "Tidewater")
		for from, id := range map[string]int64{"a provider's": r.from(src, 1, typ, "Low Tide"), "by hand": r.hand(typ, "Tide")} {
			what := fmt.Sprintf("%s, %s", typ, from)
			r.pass(id, store.PassInput{Status: "done", Finished: "2021", Score: 7})
			entry := "/entries/" + r.id(id)
			page := r.get(entry + "/match")
			contains(t, what, page, "In library", `<p class="notice">Already in your library.</p>`)
			to := r.post(entry+"/match", form("source", src, "work", "2"))
			if to != r.page(had, id)+"&match=1" {
				t.Errorf("%s: picking went to %s", what, to)
				continue
			}
			if _, err := r.st.Entry(t.Context(), r.u, id); err != nil {
				t.Errorf("%s: merged before asking: %v", what, err)
			}
			page = r.get(to)
			r.checkCatalan(to)
			contains(t, what, page, `href="`+entry+`/match" data-leave`, "be undone.")
			lacks(t, what, page, "Keep this one instead", mergeHome)
			w := r.req(http.MethodPost, "/entries/"+r.id(had)+"/merge", pageForm(page))
			if loc := w.Header().Get("Location"); loc != "/entries/"+r.id(had) {
				t.Errorf("%s: merging went to %d %s", what, w.Code, loc)
			}
			if v := toastValues(t, w); v.Get("m") != "toast.merged_twice" || v.Get("t") != "Tidewater" {
				t.Errorf("%s: toast %v", what, v)
			}
		}
		if ps, err := r.st.Passes(t.Context(), r.u, had); err != nil || len(ps) == 0 {
			t.Errorf("%s: passes %+v, %v", typ, ps, err)
		}
	}
}

// A film of TMDB's that's AniList's in the library, by its link, merges into
// that one rather than being added beside it.
func TestRematchLinkedFilm(t *testing.T) {
	t.Parallel()
	r, _, _ := newMatchRig(t)
	had := r.from("anilist", 70, "movie", "Northbound")
	e, err := r.st.Entry(t.Context(), r.u, had)
	r.do(err)
	r.do((&store.Shared{DB: r.st.DB}).SetLinks(t.Context(), e.Work.ID, store.Links{"tmdb": {"101"}}))
	for what, id := range map[string]int64{"a provider's": r.from("tmdb", 102, "movie", "Northbound Ferry"), "by hand": r.hand("movie", "north")} {
		r.pass(id, store.PassInput{Status: "done"})
		for _, f := range []url.Values{form("source", "tmdb", "work", "101"), form("link", "https://www.themoviedb.org/movie/101")} {
			if to := r.post("/entries/"+r.id(id)+"/match", f); to != r.page(had, id)+"&match=1" {
				t.Fatalf("%s, %v: picking went to %s", what, f, to)
			}
		}
		if got := r.post("/entries/"+r.id(had)+"/merge", pageForm(r.get(r.page(had, id)+"&match=1"))); got != "/entries/"+r.id(had) {
			t.Errorf("%s: merging went to %s", what, got)
		}
	}
	films, err := r.st.EntriesOfType(t.Context(), r.u, "movie")
	if err != nil || len(films) != 1 || films[0].ID != had || films[0].Work.ExternalIDs["anilist"] == nil {
		t.Errorf("films %+v, %v", films, err)
	}
}

// A game entered by hand that keeps the ID picked isn't merged into, so its
// result doesn't say so; nor does it pass for the match there is now.
func TestRematchOntoHandsID(t *testing.T) {
	t.Parallel()
	r := newMergeRig(t)
	r.client = newApp(t, r.st.DB, withSources(&anySource{listSource{id: "bgg", types: []string{"board_game"}, cands: []provider.Candidate{{Source: "bgg", ID: "2", Type: "board_game", Title: "Tidewater"}}}}))
	r.lang = "en"
	hand, err := r.st.AddEntry(t.Context(), r.u, store.NewEntry{Type: "board_game", Title: "Tide", ExternalIDs: map[string]any{"bgg": 2}})
	r.do(err)
	entry := "/entries/" + r.id(r.from("bgg", 1, "board_game", "Low Tide"))
	page := r.get(entry + "/match")
	contains(t, "results", page, "Tidewater", "Match to this one")
	lacks(t, "results", page, "In library", "Already in your library", "Matched now")
	if to := r.post(entry+"/match", form("source", "bgg", "work", "2")); to != entry {
		t.Errorf("picking went to %s", to)
	}
	// From the one by hand, it's in the library now.
	contains(t, "the one by hand", r.get("/entries/"+r.id(hand)+"/match"), "In library", "Already in your library")
}
