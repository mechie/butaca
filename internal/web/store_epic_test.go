package web

import (
	"html"
	"net/http"
	"testing"

	"github.com/mechie/butaca/internal/provider/epic"
	"github.com/mechie/butaca/internal/storesync"
)

func TestEpicForm(t *testing.T) {
	t.Parallel()
	c, _, fake, r := newStoresClient(t)
	const path = "/settings/stores/epic"
	page := c.get(path)
	contains(t, "form", page, `href="`+html.EscapeString(epic.SignInURL)+`" target="_blank" rel="noreferrer"`, "<span>Open Epic Games</span>",
		"The page after signing in", "Unofficial: signs in as Epic&#39;s launcher", "data-paste-send")

	w := c.req(http.MethodPost, path, form("input", "wr0ng-code"))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("refused: %d", w.Code)
	}
	contains(t, "refused", w.Body.String(), `role="alert">No valid code there. Open Epic Games for a new one.<`)
	lacks(t, "refused", w.Body.String(), "wr0ng-code")

	c.post(path, form("input", "s3cret-key"))
	fake.err = storesync.ErrSignedOut
	runJobs(t, r)
	contains(t, "signed out", c.get(path), `role="alert">Epic Games signed you out<`, html.EscapeString(epic.SignInURL))

	c.post("/settings", form("locale", "ca"))
	contains(t, "in Catalan", c.get(path), "La pàgina després d&#39;iniciar sessió", "No oficial: hi entra com el llançador d&#39;Epic", "Obre Epic Games")
	contains(t, "refused in Catalan", c.req(http.MethodPost, path, form("input", "wr0ng-code")).Body.String(), "No hi ha cap codi vàlid. Obre Epic Games per tenir-ne un de nou.")
}
