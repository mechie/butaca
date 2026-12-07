package web

import (
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/mechie/butaca/internal/covers"
)

func (s *server) people(w http.ResponseWriter, r *http.Request) {
	people, err := s.store.People(r.Context(), userID(r))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "people", "more", "people.title", map[string]any{"People": people})
}

func (s *server) personNew(w http.ResponseWriter, r *http.Request) {
	s.render(w, r, http.StatusOK, "person_new", "more", "", nil)
}

func (s *server) personAdd(w http.ResponseWriter, r *http.Request) {
	id, err := s.store.AddPerson(r.Context(), userID(r), r.PostForm.Get("name"))
	if err != nil {
		s.formError(w, r, err, "person_new", &page{Nav: "more"})
		return
	}
	seeOther(w, r, s.personURL(id))
}

func (s *server) personURL(id int64) string { return "/people/" + s.IDs.Encode(id) }

func (s *server) personPage(r *http.Request, id int64) (*page, error) {
	ctx, u := r.Context(), userID(r)
	p, err := s.store.Person(ctx, u, id)
	if err != nil {
		return nil, err
	}
	rec, together, err := s.store.PersonEntries(ctx, u, id)
	if err != nil {
		return nil, err
	}
	people, err := s.store.People(ctx, u)
	if err != nil {
		return nil, err
	}
	// Average score of what they recommended, over scored entries.
	var sum float64
	var n int
	for _, row := range rec {
		if row.Score != 0 {
			sum += row.Score
			n++
		}
	}
	var avg float64
	if n > 0 {
		avg = math.Round(10*sum/float64(n)) / 10
	}
	f := url.Values{}
	f.Set("name", p.Name)
	f.Set("notes", p.Notes)
	f.Set("aliases", strings.Join(p.Aliases, ", "))
	return &page{Nav: "more", Form: f, Data: map[string]any{"Images": s.Covers != nil,
		"Person": p, "Recommended": rec, "Together": together, "Average": avg, "Scored": n, "People": people,
		"Editing": r.URL.Query().Get("edit") != "",
	}}, nil
}

func (s *server) person(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	p, err := s.personPage(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.renderPage(w, r, http.StatusOK, "person", p)
}

func (s *server) personEdit(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	ctx, u, f := r.Context(), userID(r), r.PostForm
	var img imageChange
	var err error
	if s.Covers != nil {
		if img, err = imageForm(r); err != nil {
			s.fail(w, r, err)
			return
		}
	}
	photo, err := s.saveImage(img, covers.SavePhoto)
	if err == nil {
		err = s.store.UpdatePerson(ctx, u, id, f.Get("name"), f.Get("notes"), splitList(f.Get("aliases")))
		if err != nil {
			s.dropImage(photo)
		}
	}
	if err == nil && !img.none() {
		var old string
		if old, err = s.store.SetPersonPhoto(ctx, u, id, photo); err != nil {
			s.dropImage(photo)
		}
		s.dropImage(old)
	}
	if err != nil {
		p, perr := s.personPage(r, id)
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		p.Form = f
		p.Data["Editing"] = true
		s.formError(w, r, err, "person", p)
		return
	}
	seeOther(w, r, s.personURL(id))
}

func splitList(s string) []string {
	var out []string
	for v := range strings.SplitSeq(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func (s *server) personMerge(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	// Merge the chosen duplicate into this person.
	from := s.formID(r.PostForm, "from")
	if err := s.store.MergePeople(r.Context(), userID(r), id, from); err != nil {
		p, perr := s.personPage(r, id)
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "person", p)
		return
	}
	seeOther(w, r, s.personURL(id))
}

func (s *server) personDeleteConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	p, err := s.store.Person(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.confirm(w, r, "confirm.delete_person", p.Name, s.personURL(id))
}

func (s *server) personDelete(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	if err := s.store.TrashPerson(r.Context(), userID(r), id); err != nil {
		s.fail(w, r, err)
		return
	}
	seeOther(w, r, "/people")
}
