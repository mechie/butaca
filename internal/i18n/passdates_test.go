package i18n

import (
	"testing"

	"github.com/mechie/butaca/internal/fuzzy"
)

func TestPassDates(t *testing.T) {
	en, ca := For("en"), For("ca")
	for _, c := range []struct {
		typ               string
		started, finished fuzzy.Date
		en, ca            string
	}{
		{"movie", "", "2024", "Watched 2024", "Vist: 2024"},
		{"movie", "2024", "2024", "Watched 2024", "Vist: 2024"},
		{"book", "2026-11", "2026-11", "Read Nov 2026", "Llegit: nov. 2026"},
		{"game", "2024", "2026", "Played 2024 – 2026", "Jugat: 2024 – 2026"},
		{"podcast", "2024", "", "Started 2024", "Començat: 2024"},
		{"other", "", "", "", ""},
	} {
		if got := en.PassDates(c.typ, c.started, c.finished); got != c.en {
			t.Errorf("%+v: %q", c, got)
		}
		if got := ca.PassDates(c.typ, c.started, c.finished); got != c.ca {
			t.Errorf("%+v: %q", c, got)
		}
	}
}
