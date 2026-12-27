package e2e

import (
	"net/http"
	"testing"

	"github.com/chromedp/chromedp"
)

// A store with a sign-in of its own: there and back in the same tab, with
// nothing to type.
func TestStoreSignIn(t *testing.T) {
	s := start(t, seeded)
	const page = "/settings/stores/itch"
	s.open(page)
	s.tapToLoad(`form[action="` + page + `/disconnect"] button`)
	s.open(page)
	s.shot("sign-in")
	if s.count(`main [name=input]`) != 0 {
		t.Error("something to type")
	}
	s.open("/settings")
	s.tapToLoad(`a[href="` + page + `/sign-in"]`)
	if p := s.path(); p != page {
		t.Errorf("back on %s", p)
	}
	if s.count(`form[action="`+page+`/disconnect"]`) != 1 {
		t.Error("not connected")
	}

	step(s, "an old sign-in", chromedp.NavigateResponse(s.base+page+"/callback?code=abc&state=old"))
	s.settle()
	s.wantStatus(http.StatusBadRequest)
	s.shot("sign-in-expired")
	s.wantContains("main > .error[role=alert]", "expired")
}
