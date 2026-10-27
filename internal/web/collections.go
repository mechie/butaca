package web

import (
	"net/http"
	"strconv"

	"github.com/mechie/butaca/internal/store"
)

func collectionURL(id int64) string { return "/collections/" + strconv.FormatInt(id, 10) }

func (s *server) collections(w http.ResponseWriter, r *http.Request) {
	cs, err := s.store.Collections(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "collections", "more", "collections.title", map[string]any{
		"Collections": cs, "Kinds": store.CollectionKinds,
	})
}

func (s *server) collectionAdd(w http.ResponseWriter, r *http.Request) {
	id, err := s.store.CollectionByName(r.Context(), userID(r), r.PostFormValue("name"), r.PostFormValue("kind"))
	if err != nil {
		cs, cerr := s.store.Collections(r.Context(), userID(r))
		if cerr != nil {
			s.fail(w, r, cerr)
			return
		}
		s.formError(w, r, err, "collections", &page{Nav: "more", Title: "collections.title",
			Data: map[string]any{"Collections": cs, "Kinds": store.CollectionKinds}})
		return
	}
	http.Redirect(w, r, collectionURL(id), http.StatusSeeOther)
}

func (s *server) collection(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	c, items, err := s.store.Collection(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "collection", "more", "", map[string]any{
		"Collection": c, "Items": items, "Kinds": store.CollectionKinds, "Editing": r.URL.Query().Get("edit") != "",
	})
}

func (s *server) collectionEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	f := r.PostForm
	if err := s.store.UpdateCollection(r.Context(), userID(r), id, f.Get("name"), f.Get("kind"), f.Get("notes")); err != nil {
		c, items, cerr := s.store.Collection(r.Context(), userID(r), id)
		if cerr != nil {
			s.fail(w, r, cerr)
			return
		}
		s.formError(w, r, err, "collection", &page{Nav: "more", Data: map[string]any{
			"Collection": c, "Items": items, "Kinds": store.CollectionKinds, "Editing": true,
		}})
		return
	}
	http.Redirect(w, r, collectionURL(id), http.StatusSeeOther)
}

func (s *server) collectionDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	c, _, err := s.store.Collection(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_collection", c.Name, collectionURL(id))
}

func (s *server) collectionDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.TrashCollection(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, "/collections", http.StatusSeeOther)
}

func (s *server) collectionMove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	work, ok2 := pathID(r, "work")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.MoveInCollection(r.Context(), userID(r), id, work, r.PostFormValue("dir") == "up"); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, collectionURL(id)+"?edit=1", http.StatusSeeOther)
}

func (s *server) collectionRemove(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	work, ok2 := pathID(r, "work")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.RemoveFromCollection(r.Context(), userID(r), id, work); err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, collectionURL(id)+"?edit=1", http.StatusSeeOther)
}

// entryCollect adds an entry's work to a collection named on the item
// page, creating the collection (as a series) if it's new.
func (s *server) entryCollect(w http.ResponseWriter, r *http.Request) {
	id, ok := pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u := r.Context(), userID(r)
	cid, err := s.store.CollectionByName(ctx, u, r.PostFormValue("name"), "series")
	if err == nil {
		err = s.store.AddToCollection(ctx, u, cid, id, 0)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	http.Redirect(w, r, entryURL(id), http.StatusSeeOther)
}
