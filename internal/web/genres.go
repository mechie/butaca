package web

import (
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/i18n"
)

// genreLink is a genre as a link to the library filtered on it.
type genreLink struct {
	ID, Name string
}

// genreLinks names the genre IDs in the viewer's language, in
// alphabetical order.
func genreLinks(p *i18n.Printer, ids []string) []genreLink {
	out := make([]genreLink, 0, len(ids))
	for _, id := range ids {
		out = append(out, genreLink{id, p.T("genre." + id)})
	}
	slices.SortFunc(out, func(a, b genreLink) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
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

// genreChoice makes a picker of ids, in that order, with the picked ones
// checked and the first peek of the others in view.
func genreChoice(p *i18n.Printer, ids, picked []string, peek int, toggle string) genrePicker {
	var g genrePicker
	shown := 0
	for _, id := range ids {
		c := genreChip{ID: id, Name: p.T("genre." + id), Picked: slices.Contains(picked, id)}
		if !c.Picked {
			c.Rest = shown >= peek
			shown++
		}
		if c.Rest {
			g.Rest++
		}
		g.Chips = append(g.Chips, c)
	}
	g.Toggle = toggle
	return g
}

// genreNames lists ids in alphabetical order of their names.
func genreNames(p *i18n.Printer, ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, l := range genreLinks(p, ids) {
		out = append(out, l.ID)
	}
	return out
}
