package web

import "github.com/mechie/butaca/internal/provider/battlenet"

func init() {
	storeForms["battlenet"] = storeForm{
		Open:    []storeLink{{battlenet.GamesURL, "stores.battlenet.games"}, {battlenet.ClassicURL, "stores.battlenet.classic"}},
		Label:   "stores.battlenet.pages",
		Hint:    "stores.battlenet.hint",
		Invalid: "stores.battlenet.refused",
		Area:    true,
		// Its two lists, read on its site while signed in there.
		Bookmark: battlenet.AccountURL,
	}
}
