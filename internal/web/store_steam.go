package web

func init() {
	storeForms["steam"] = storeForm{
		Label: "steam.id_label", Hint: "steam.id_hint", Invalid: "steam.invalid_id", Private: "steam.private", Unwished: "wish.none",
		Privacy: "https://steamcommunity.com/my/edit/settings", Shown: true,
	}
}
