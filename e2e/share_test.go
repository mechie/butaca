package e2e

import (
	"net/url"
	"strings"
	"testing"
)

// The share target, as Android's share sheet opens it: GET /share with
// what another app shared. The app here has no provider keys, so every
// link takes the "no provider can look it up" path: the add page,
// prefilled, with a "Recommended by" prompt. The provider path is covered
// by internal/web's tests with fake sources.
func TestShareTarget(t *testing.T) {
	s := start(t, withoutJS)

	// A board game link inside the text, the page title in the title.
	bgg := "https://boardgamegeek.com/boardgame/12345/harbor-masters"
	s.open("/share?" + url.Values{"title": {"Harbor Masters | Board Game | BoardGameGeek"}, "text": {"Look: " + bgg}}.Encode())
	if p := s.path(); !strings.HasPrefix(p, "/add?") {
		t.Fatalf("landed on %s, want the add page", p)
	}
	if got := s.value(addForm + ` input[name=title]`); got != "Harbor Masters" {
		t.Errorf("title %q", got)
	}
	if n := s.count(addForm + ` input[name=type][value=board_game]:checked`); n != 1 {
		t.Error("board game isn't picked")
	}
	if got := s.attr(`[data-hook=shared-link] a`, "href"); got != bgg {
		t.Errorf("shared link %q", got)
	}
	s.typeIn(addForm+` input[name=people]`, "Alex")
	s.tapToLoad(addForm + ` button[name=then][value=backlog]`)
	s.entryID()
	s.wantContains("[data-hook=badges]", "Backlog")
	s.wantContains("main", "Alex")

	// A provider's link with that provider not configured: its type and
	// the title from its slug, to search or add by hand.
	s.open("/share?" + url.Values{"url": {"https://www.themoviedb.org/movie/101-northbound"}}.Encode())
	if got := s.value(`form[method=get][action="/add"] input[name=q]`); got != "northbound" {
		t.Errorf("search %q", got)
	}
	if n := s.count(`form[method=get][action="/add"] input[name=type][value=movie]:checked`); n != 1 {
		t.Error("movie isn't picked")
	}
}
