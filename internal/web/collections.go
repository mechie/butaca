package web

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

func (s *server) collectionURL(id int64) string { return "/collections/" + s.IDs.Encode(id) }

// collectionsData is the Collections page: the ones of those Show
// picks (store.FindCollections) whose name holds Query, Grow of them.
// Own and Linked count each kind, to offer the choice when there are
// both (or one was picked).
type collectionsData struct {
	Collections []store.Collection
	Query, Show string
	Own, Linked int
	Grow        growth
}

// collectionNewData is the form for a new collection, of one of Kinds.
type collectionNewData struct {
	Kinds []string
}

// collectionData is a collection's page. Absent are its works the user
// could add, by work, when it is shared; SourceURL is its page at the
// source.
type collectionData struct {
	Collection store.Collection
	Items      []store.CollectionItem
	Absent     map[int64]*result
	Kinds      []string
	SourceURL  string
	Editing    bool
}

func (s *server) collections(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	own, linked, err := s.store.CollectionCounts(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	show := q.Get("show")
	if show != store.OwnCollections && show != store.LinkedCollections {
		show = store.AllCollections
	}
	g := s.growing(q)
	cs, total, err := s.store.FindCollections(r.Context(), userID(r), query, show, g.window())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	params := searchParams(query)
	if show != store.AllCollections {
		params.Set("show", show)
	}
	s.render(w, r, http.StatusOK, "collections", "more", "collections.title", collectionsData{
		Collections: cs, Query: query, Show: show, Own: own, Linked: linked,
		Grow: s.grown(g, total, "/collections", params),
	})
}

func (s *server) collectionNew(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "collection_new", "more", "", collectionNewData{Kinds: store.CollectionKinds})
}

func (s *server) collectionAdd(w http.ResponseWriter, r *http.Request) {
	id, err := s.store.CollectionByName(r.Context(), userID(r), r.PostFormValue("name"), r.PostFormValue("kind"))
	if err != nil {
		s.formError(w, r, err, "collection_new", &page{Nav: "more",
			Data: collectionNewData{Kinds: store.CollectionKinds}})
		return
	}
	seeOther(w, r, s.collectionURL(id))
}

// collectionValues is c as its edit form shows it.
func collectionValues(c store.Collection) url.Values {
	return url.Values{"name": {c.Name}, "kind": {c.Kind}, "notes": {c.Notes}}
}

func (s *server) collection(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	c, items, err := s.store.Collection(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	absent, err := s.absentResults(r, c, items)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "collection", &page{Nav: "more",
		Form: filled(collectionValues(c)),
		Data: collectionData{
			Collection: c, Items: items, Kinds: store.CollectionKinds, Editing: r.URL.Query().Get("edit") != "",
			SourceURL: seriesURL(c), Absent: absent,
		}})
}

// absentResults are the works of a shared collection the user could add,
// by work, as Add's sheet shows a search result: from what is stored, no
// provider asked.
func (s *server) absentResults(r *http.Request, c store.Collection, items []store.CollectionItem) (map[int64]*result, error) {
	if !c.Shared {
		return nil, nil
	}
	absent, err := s.store.CollectionAbsent(r.Context(), userID(r), c.ID)
	if err != nil {
		return nil, err
	}
	numbers := map[int64]string{}
	for _, it := range items {
		numbers[it.WorkID] = it.SeriesNumber
	}
	printer := reqCtx(r.Context()).printer
	out := make(map[int64]*result, len(absent))
	for _, a := range absent {
		res := result{Candidate: provider.Candidate{Type: a.Work.Type, Title: a.Work.Shown(), ReleaseDate: a.Work.ReleaseDate,
			Overview: describeWork(a.Work, a.Metadata)}}
		if a.Work.OriginalTitle != res.Title {
			res.OriginalTitle = a.Work.OriginalTitle
		}
		if n := numbers[a.Work.ID]; n != "" {
			res.Hint = printer.T("collections.number", n)
		}
		res.Source = workSource(a.Work)
		if l, ok := sourceFor(a.Work); ok && l.Provider == res.Source {
			res.Page = l.URL
		}
		if a.Work.CoverPath != "" {
			res.Thumb = "/covers/" + covers.Thumb(a.Work.CoverPath)
		}
		out[a.Work.ID] = &res
	}
	return out, nil
}

// collectionTrack adds a work of a shared collection to the library.
// Starting or finishing it goes on to the log sheet, which comes back
// here; the backlog and just adding it stay here.
func (s *server) collectionTrack(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	work, okWork := s.pathID(r, "work")
	then := r.PostForm.Get("then")
	if !ok || !okWork || !slices.Contains([]string{afterStart, afterDone, afterBacklog, afterNothing}, then) {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	entryID, err := s.store.TrackCollectionWork(ctx, u, id, work, then == afterBacklog)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	here := s.collectionURL(id)
	if then == afterStart || then == afterDone {
		seeOther(w, r, s.sheetURL(entryID, then, url.Values{"back": {here}}))
		return
	}
	e, err := s.store.Entry(ctx, u, entryID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	msg := "toast.added"
	if then == afterBacklog {
		msg = "toast.backlogged"
	}
	s.setToast(w, toast{Msg: msg, Title: e.Work.Shown()})
	seeOther(w, r, here)
}

func (s *server) collectionEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	var f url.Values
	if err := s.shared.Together(r.Context(), func(ctx context.Context) error {
		c, _, err := s.store.Collection(ctx, userID(r), id)
		if err != nil {
			return err
		}
		f = collectionFields.merged(r.PostForm, collectionValues(c))
		return s.store.UpdateCollection(ctx, userID(r), id, f.Get("name"), f.Get("kind"), f.Get("notes"))
	}); err != nil {
		c, items, cerr := s.store.Collection(r.Context(), userID(r), id)
		if cerr != nil {
			s.fail(w, r, cerr)
			return
		}
		s.formError(w, r, err, "collection", &page{Nav: "more", Form: f, Data: collectionData{SourceURL: seriesURL(c),
			Collection: c, Items: items, Kinds: store.CollectionKinds, Editing: true,
		}})
		return
	}
	seeOther(w, r, s.collectionURL(id))
}

func (s *server) collectionDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	c, _, err := s.store.Collection(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_collection", c.Name, s.collectionURL(id))
}

func (s *server) collectionDelete(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.TrashCollection(ctx, u, id)
	}); ok {
		seeOther(w, r, "/collections")
	}
}

func (s *server) collectionMove(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	work, ok2 := s.pathID(r, "work")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.MoveInCollection(r.Context(), userID(r), id, work, r.PostFormValue("dir") == "up"); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, s.collectionURL(id)+"?edit=1")
}

func (s *server) collectionRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	work, ok2 := s.pathID(r, "work")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	_, items, err := s.store.Collection(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.store.RemoveFromCollection(r.Context(), userID(r), id, work); err != nil {
		s.fail(w, r, err)
		return
	}
	for _, it := range items {
		if it.WorkID == work {
			s.setToast(w, toast{Msg: "toast.removed", Title: it.Title})
		}
	}
	seeOther(w, r, s.collectionURL(id)+"?edit=1")
}

// entryCollect adds an entry's work to a collection named on the item
// page, creating the collection (as a series) if it's new; its toast
// says which happened.
func (s *server) entryCollect(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(ctx, u, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	name := strings.Join(strings.Fields(r.PostFormValue("name")), " ")
	t := toast{Msg: "toast.collection_new", Title: name}
	mine, err := s.store.CollectionNames(ctx, u)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if i := slices.IndexFunc(mine, func(n string) bool { return strings.EqualFold(n, name) }); i >= 0 {
		t = toast{Msg: "toast.collected", Title: mine[i]}
		in, err := s.store.WorkCollections(ctx, u, e.Work.ID)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		if slices.ContainsFunc(in, func(c store.Collection) bool { return !c.Shared && strings.EqualFold(c.Name, name) }) {
			t.Msg = "toast.collected_already"
		}
	}
	if err := s.store.CollectEntry(ctx, u, id, name, "series"); err != nil {
		s.entryFormError(w, r, id, "collections", err)
		return
	}
	s.setToast(w, t)
	seeOther(w, r, s.entryURL(id))
}

func (s *server) collectionFollow(w http.ResponseWriter, r *http.Request) {
	follow := r.PostForm.Get("follow") == "1"
	if id, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.FollowSeries(ctx, u, id, follow)
	}); ok {
		if c, _, err := s.store.Collection(r.Context(), userID(r), id); err == nil {
			msg := "toast.unfollowed"
			if follow {
				msg = "toast.followed"
			}
			s.setToast(w, toast{Msg: msg, Title: c.Name})
		}
		seeOther(w, r, s.collectionURL(id))
	}
}
