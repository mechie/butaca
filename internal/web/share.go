package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
)

// shareData is the page a shared Link opens: the Entry it is already in
// the library as, else the provider Work with its Page and Thumb, and
// who to say recommended it.
type shareData struct {
	Link, Search string
	Entry        *store.Entry
	Work         *provider.Work
	Page, Thumb  string
	People       store.PeopleChoices
	Recommenders []store.PersonSummary
}

// share is the Web Share Target (the manifest's share_target): sharing a
// link from another app opens GET /share?title=…&text=…&url=…. It never
// writes, and never fetches the shared link: it parses it, and asks that
// link's provider about the work through the provider's client.
//
// A link a provider knows shows the work with a "Recommended by" prompt
// and an add-to-backlog button (POST /share), or says the work is already
// in the library. Anything else goes to the add page, prefilled, which
// keeps the link and the prompt (share mode). The add page's results then
// come back here as source, type and id.
func (s *server) share(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	l := sharelink.Parse(sharelink.Find(q.Get("url"), q.Get("text")))
	title := sharelink.Title(l, q.Get("title"), q.Get("text"))
	if src := q.Get("source"); src != "" {
		// Picked on the add page in share mode.
		l.Source, l.Kind, l.Ref, l.Type = src, sharelink.KindID, q.Get("id"), q.Get("type")
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	src, typ, id := s.resolveLink(ctx, l)
	if src == nil {
		s.shareFallback(w, r, l, title)
		return
	}
	// Already in the library: no need to ask the provider.
	entryID, err := s.store.CatalogEntry(r.Context(), userID(r), typ, src.ID(), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var work *provider.Work
	if entryID == 0 {
		if work, err = src.Fetch(ctx, typ, id); err != nil {
			s.Log.Warn("share: provider fetch failed", "provider", src.ID(), "err", err)
			s.shareFallback(w, r, l, title)
			return
		}
		// An anime shared from TMDB (or IMDb) is AniList's, as if added
		// from there.
		if alt, altID := s.animeFor(ctx, src.ID(), typ, id, work); alt != nil {
			if entryID, err = s.store.CatalogEntry(r.Context(), userID(r), typ, alt.ID(), altID); err != nil {
				s.fail(w, r, err)
				return
			}
			if entryID == 0 {
				if aw, err := alt.Fetch(ctx, typ, altID); err == nil {
					work = aw
				} else {
					s.Log.Warn("share: provider fetch failed", "provider", alt.ID(), "err", err)
				}
			}
		}
	}
	data := shareData{Link: l.URL, Search: shareSearchURL(typ, title, l.URL)}
	if entryID != 0 {
		e, err := s.store.Entry(r.Context(), userID(r), entryID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		data.Entry = &e
	} else {
		data.Work, data.Page = work, resultPage(work.Source, work.Type, work.ID, work.URL)
		data.Thumb = s.thumbURL(work.Source, work.CoverURL)
	}
	names, err := s.store.PeopleChoices(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	people, err := s.store.People(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	data.People, data.Recommenders = names, topRecommenders(people)
	s.render(w, r, http.StatusOK, "share", "add", "share.title", data)
}

// resolveLink names the provider work a link is: its source, type and
// ID, asking the provider when the link names it some other way (a
// slug). src is nil when no configured source knows it.
func (s *server) resolveLink(ctx context.Context, l sharelink.Link) (src provider.Source, typ, id string) {
	src = s.source(l.Source)
	if !l.Recognized() || src == nil || (l.Type != "" && !slices.Contains(src.Types(), l.Type)) {
		return nil, "", ""
	}
	if l.Kind == sharelink.KindID {
		return src, l.Type, l.Ref
	}
	res, ok := src.(provider.Resolver)
	if !ok {
		return nil, "", ""
	}
	typ, id, err := res.Resolve(ctx, l.Kind, l.Ref)
	if err != nil {
		s.Log.Warn("resolving link failed", "provider", src.ID(), "kind", l.Kind, "err", err)
		return nil, "", ""
	}
	if !slices.Contains(src.Types(), typ) {
		return nil, "", ""
	}
	return src, typ, id
}

// topRecommenders are the people who recommend the most, to pick from.
func topRecommenders(people []store.PersonSummary) []store.PersonSummary {
	people = slices.DeleteFunc(people, func(p store.PersonSummary) bool { return p.Recommended == 0 })
	slices.SortStableFunc(people, func(a, b store.PersonSummary) int { return b.Recommended - a.Recommended })
	return people[:min(len(people), 6)]
}

// animeFor returns AniList and its entry for a TMDB show or film that is
// anime, when Wikidata links the two; nil otherwise. Only Japanese
// animation (by TMDB's genres, language and country) asks Wikidata.
func (s *server) animeFor(ctx context.Context, source, typ, id string, w *provider.Work) (provider.Source, string) {
	al := s.source("anilist")
	if source != "tmdb" || s.Wikidata == nil || al == nil || !slices.Contains(al.Types(), typ) || !tmdbAnime(w.Raw) {
		return nil, ""
	}
	alID, err := s.Wikidata.AniListFor(ctx, typ, id)
	if err != nil {
		s.Log.Warn("share: wikidata lookup failed", "err", err)
		return nil, ""
	}
	if alID == "" {
		return nil, ""
	}
	return al, alID
}

// tmdbAnime reports whether a TMDB snapshot is Japanese animation.
func tmdbAnime(raw json.RawMessage) bool {
	var d struct {
		Genres []struct {
			ID int `json:"id"`
		} `json:"genres"`
		Language  string   `json:"original_language"`
		Countries []string `json:"origin_country"`
	}
	if json.Unmarshal(raw, &d) != nil {
		return false
	}
	japanese := d.Language == "ja" || slices.Contains(d.Countries, "JP")
	for _, g := range d.Genres {
		if g.ID == 16 { // Animation
			return japanese
		}
	}
	return false
}

// shareFallback sends a link no provider can look up to the add page,
// with the type the link's site makes obvious and the shared title.
func (s *server) shareFallback(w http.ResponseWriter, r *http.Request, l sharelink.Link, title string) {
	seeOther(w, r, shareSearchURL(l.Type, title, l.URL))
}

func shareSearchURL(typ, title, link string) string {
	v := url.Values{"q": {title}, "shared": {link}}
	if typ != "" {
		v.Set("type", typ)
	}
	return "/add?" + v.Encode()
}

// shareSave adds a provider work with its recommendation, in one step:
// to the backlog unless it's started or finished, then goes where the
// button says.
func (s *server) shareSave(w http.ResponseWriter, r *http.Request) {
	f := r.PostForm
	typ, id := f.Get("type"), f.Get("id")
	src := s.source(f.Get("source"))
	if src == nil || !slices.Contains(src.Types(), typ) || id == "" {
		s.notFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), searchTimeout)
	defer cancel()
	work, err := src.Fetch(ctx, typ, id)
	if err != nil {
		s.Log.Warn("share: provider fetch failed", "provider", src.ID(), "err", err)
		// Back is where it can be entered by hand, as the page itself links
		// to, with who recommended it kept.
		back := shareSearchURL(typ, f.Get("title"), f.Get("shared")) + "&" + url.Values{"people": {strings.Trim(recommenders(f), ", ")},
			"free_text": {f.Get("free_text")}, "note": {f.Get("note")}}.Encode()
		s.render(w, r, http.StatusBadGateway, "message", "add", "share.title", messageData{Message: providerProblem(err), Back: back})
		return
	}
	then := f.Get("then")
	added, err := s.addFetched(r, src, typ, work, then != afterStart && then != afterDone, func(ctx context.Context, entryID int64) error {
		return s.addRecommender(r.WithContext(ctx), entryID)
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.afterAdd(w, r, added, then)
}

func (s *server) addRecommender(r *http.Request, entryID int64) error {
	f := r.PostForm
	names := recommenders(f)
	if len(store.SplitNames(names)) == 0 && strings.TrimSpace(f.Get("free_text")) == "" {
		return nil
	}
	return s.store.AddRecommendation(r.Context(), userID(r), entryID, names, f.Get("free_text"), f.Get("note"), "")
}

// recommenders are the names a recommendation form gives: the people
// picked (person) and anyone typed in (people).
func recommenders(f url.Values) string {
	return strings.Join(append(slices.Clone(f["person"]), f.Get("people")), ", ")
}

// sharedExternalIDs is what a custom work added from a shared link keeps
// of it: the BoardGameGeek ID (BGG links land here when BGG isn't
// configured).
func sharedExternalIDs(link string) map[string]any {
	if id, err := strconv.ParseInt(sharelink.Parse(link).BGGID(), 10, 64); err == nil {
		return map[string]any{"bgg": id}
	}
	return nil
}
