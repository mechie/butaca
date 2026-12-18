package web

import (
	"cmp"
	"net/http"
	"slices"

	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
)

// genreLink is a genre as a link to the library filtered on it.
type genreLink struct {
	ID, Name string
}

// byName orders names alphabetically in either language: case and
// accents don't count ("Ciència" before "Comèdia"), then the name itself
// breaks a tie.
func byName(a, b string) int {
	return cmp.Or(cmp.Compare(titles.Plain(a), titles.Plain(b)), cmp.Compare(a, b))
}

// genreLinks names the known genre IDs in the viewer's language, in
// alphabetical order.
func genreLinks(p *i18n.Printer, ids []string) []genreLink {
	out := make([]genreLink, 0, len(ids))
	for _, id := range ids {
		if store.IsGenre(id) {
			out = append(out, genreLink{id, p.T("genre." + id)})
		}
	}
	slices.SortFunc(out, func(a, b genreLink) int { return byName(a.Name, b.Name) })
	return out
}

// genreNames lists ids in alphabetical order of their names.
func genreNames(p *i18n.Printer, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, l := range genreLinks(p, ids) {
		out = append(out, l.ID)
	}
	return out
}

// genresByUse orders the library's genres for its filter: the top most
// common first (a tie by name), then the rest by name. picked genres
// that no entry has (a saved view's) join the rest, so they can be
// unpicked.
func genresByUse(p *i18n.Printer, counts []store.GenreCount, picked []string, top int) []string {
	counts = slices.Clone(counts)
	slices.SortFunc(counts, func(a, b store.GenreCount) int {
		return cmp.Or(cmp.Compare(b.Entries, a.Entries), byName(p.T("genre."+a.Genre), p.T("genre."+b.Genre)))
	})
	counts = slices.DeleteFunc(counts, func(c store.GenreCount) bool { return !store.IsGenre(c.Genre) })
	var head, rest []string
	for i, c := range counts {
		if i < top {
			head = append(head, c.Genre)
		} else {
			rest = append(rest, c.Genre)
		}
	}
	for _, g := range picked {
		if !slices.Contains(head, g) && !slices.Contains(rest, g) {
			rest = append(rest, g)
		}
	}
	return append(head, genreNames(p, rest)...)
}

// genrePicker is a set of genre checkboxes that peeks out: the picked
// ones and the first few stay in view, and a chip opens the rest.
// Toggle is the message on that chip; Rest says how many it opens.
type genrePicker struct {
	Chips  []genreChip
	Rest   int
	Toggle string
}

// genreChip is one genre in a picker; a Rest chip shows once it's opened.
type genreChip struct {
	ID, Name     string
	Picked, Rest bool
}

// customGenres is the picker of a custom work's genres, every one A to
// Z, all but the picked ones behind the chip that opens them.
func customGenres(r *http.Request, picked []string) genrePicker {
	p := reqCtx(r.Context()).printer
	return genreChoice(p, genreNames(p, store.GenreIDs), picked, 0, "genre.label")
}

// genreChoice makes a picker of ids, in that order, with the picked ones
// checked and in view, and the first peek of ids in view too.
func genreChoice(p *i18n.Printer, ids, picked []string, peek int, toggle string) genrePicker {
	g := genrePicker{Toggle: toggle}
	for i, id := range ids {
		c := genreChip{ID: id, Name: p.T("genre." + id), Picked: slices.Contains(picked, id)}
		c.Rest = !c.Picked && i >= peek
		if c.Rest {
			g.Rest++
		}
		g.Chips = append(g.Chips, c)
	}
	return g
}
