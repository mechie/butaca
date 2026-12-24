package web

import (
	"context"
	"math"
	"net/http"
	"net/url"
	"strings"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/store"
)

// peopleData is the People page: the people whose name or an alias
// holds Query, Grow of them.
type peopleData struct {
	People []store.PersonSummary
	Query  string
	Grow   growth
}

func (s *server) people(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	query := strings.TrimSpace(q.Get("q"))
	g := s.growing(q)
	people, total, err := s.store.FindPeople(r.Context(), userID(r), query, g.window())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "people", "more", "people.title", peopleData{
		People: people, Query: query, Grow: s.grown(g, total, "/people", searchParams(query)),
	})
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

// personData is a person's page: what they recommended and what was
// done with them. Images says photos can be uploaded.
type personData struct {
	Person                store.Person
	Recommended, Together []store.Row
	Average               float64 // of the recommended entries' scores
	Scored                int     // how many of them have one
	People                []store.PersonSummary
	Images, Editing       bool
}

// personValues is p as its edit form shows them.
func personValues(p store.Person) url.Values {
	return url.Values{"name": {p.Name}, "notes": {p.Notes}, "aliases": {strings.Join(p.Aliases, ", ")}}
}

func (s *server) personPage(r *http.Request, id int64) (*page, *personData, error) {
	ctx, u := r.Context(), userID(r)
	p, err := s.store.Person(ctx, u, id)
	if err != nil {
		return nil, nil, err
	}
	rec, together, err := s.store.PersonEntries(ctx, u, id)
	if err != nil {
		return nil, nil, err
	}
	people, err := s.store.People(ctx, u)
	if err != nil {
		return nil, nil, err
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
	d := &personData{Images: s.Covers != nil,
		Person: p, Recommended: rec, Together: together, Average: avg, Scored: n, People: people,
		Editing: r.URL.Query().Get("edit") != "",
	}
	return &page{Nav: "more", Form: filled(personValues(p)), Data: d}, d, nil
}

func (s *server) person(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	p, _, err := s.personPage(r, id)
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
	photo, imgErr := s.saveImage(img, covers.SavePhoto)
	err = s.shared.Together(ctx, func(ctx context.Context) error {
		p, err := s.store.Person(ctx, u, id)
		if err != nil {
			return err
		}
		now := personValues(p)
		f = personFields.merged(r.PostForm, now)
		if imgErr != nil {
			return imgErr
		}
		aliases := p.Aliases // one can have a comma in it
		if f.Get("aliases") != now.Get("aliases") {
			aliases = splitList(f.Get("aliases"))
		}
		return s.store.UpdatePerson(ctx, u, id, f.Get("name"), f.Get("notes"), aliases)
	})
	if err != nil {
		s.dropImage(photo)
	}
	if err == nil && !img.none() {
		var old string
		if old, err = s.store.SetPersonPhoto(ctx, u, id, photo); err != nil {
			s.dropImage(photo)
		}
		s.dropImage(old)
	}
	if err != nil {
		p, d, perr := s.personPage(r, id)
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		p.Form = f
		d.Editing = true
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

// personMergeConfirm says what merging the chosen duplicate (from) into
// this person would move, before anything does: a merge can't be undone.
func (s *server) personMergeConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	from := s.formID(r.URL.Query(), "from")
	if !ok || from == 0 {
		s.notFound(w, r)
		return
	}
	m, err := s.store.MergePreview(r.Context(), userID(r), id, from)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	pr := reqCtx(r.Context()).printer
	var lines []string
	for _, n := range []struct {
		id string
		n  int
	}{{"merge.passes", m.Passes}, {"merge.plays", m.Plays}, {"merge.recommendations", m.Recommendations}, {"merge.aliases", len(m.From.Aliases)}} {
		if n.n > 0 {
			lines = append(lines, pr.N(n.id, n.n))
		}
	}
	if m.NameAlias {
		lines = append(lines, pr.T("merge.name_alias", m.From.Name))
	}
	if m.Photo {
		lines = append(lines, pr.T("merge.photo"))
	}
	if m.From.Notes != "" {
		lines = append(lines, pr.T("merge.notes", m.Into.Name))
	}
	s.render(w, r, http.StatusOK, "confirm", "more", "confirm.title", confirmData{
		Text: pr.T("merge.confirm", m.From.Name, m.Into.Name) + " " + pr.T("merge.undo", m.From.Name), Lines: lines, Notes: m.From.Notes,
		Action: r.URL.Path, Back: s.personURL(id), Hidden: map[string]string{"from": s.IDs.Encode(from)},
		Button: "people.merge_button", Class: "primary",
	})
}

func (s *server) personMerge(w http.ResponseWriter, r *http.Request) {
	ctx, u := r.Context(), userID(r)
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	// Merge the chosen duplicate into this person.
	from := s.formID(r.PostForm, "from")
	m, err := s.store.MergePreview(ctx, u, id, from)
	if err == nil {
		err = s.store.MergePeople(ctx, u, id, from)
	}
	if err != nil {
		p, _, perr := s.personPage(r, id)
		if perr != nil {
			s.fail(w, r, perr)
			return
		}
		s.formError(w, r, err, "person", p)
		return
	}
	pr := reqCtx(ctx).printer
	var moved []string
	for _, n := range []struct {
		id string
		n  int
	}{{"count.passes", m.Passes}, {"count.plays", m.Plays}, {"count.recommendations", m.Recommendations}} {
		if n.n > 0 {
			moved = append(moved, pr.N(n.id, n.n))
		}
	}
	s.setToast(w, toast{Msg: "toast.merged_person", Title: m.From.Name, Summary: strings.Join(moved, " · ")})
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
	if _, ok := s.act(w, r, func(ctx context.Context, u, id int64) error {
		return s.store.TrashPerson(ctx, u, id)
	}); ok {
		seeOther(w, r, "/people")
	}
}
