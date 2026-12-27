package web

import (
	"net/http"
	"testing"

	"github.com/mechie/butaca/internal/storesync"
)

func TestStoreGOG(t *testing.T) {
	t.Parallel()
	c, gog, _, r := newStoresClient(t)
	const path = "/settings/stores/gog"
	words := []struct{ locale, privacy, label, hint, invalid, gone string }{
		{"en", "GOG privacy settings", ">Username or profile link\n", "Your full game library must be visible to all visitors", "GOG has no such profile", "GOG no longer has this profile"},
		{"ca", "Privacitat a GOG", ">Nom d&#39;usuari o enllaç del perfil\n", "La teva biblioteca de jocs completa ha de ser visible per a tots els visitants", "GOG no té cap perfil així", "GOG ja no té aquest perfil"},
	}
	for _, w := range words {
		c.post("/settings", form("locale", w.locale))
		contains(t, w.locale, c.get(path), `href="https://www.gog.com/account/settings/privacy" target="_blank" rel="noreferrer"`, w.privacy, w.label, w.hint, "data-paste-send")
		refused := c.req(http.MethodPost, path, form("input", "no-such-player"))
		if refused.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s: an unknown name: %d", w.locale, refused.Code)
		}
		contains(t, w.locale, refused.Body.String(), `role="alert">`+w.invalid+"<", `class="invalid"`, `value="no-such-player"`)
	}

	c.post(path, form("input", "s3cret-key"))
	gog.err = storesync.ErrSignedOut
	runJobs(t, r)
	for _, w := range words {
		c.post("/settings", form("locale", w.locale))
		contains(t, w.locale, c.get(path), `role="alert">`+w.gone+"<", `name="input"`)
		contains(t, w.locale, c.get("/inbox"), w.gone)
	}
}
