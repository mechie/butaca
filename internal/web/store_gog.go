package web

func init() {
	storeForms["gog"] = storeForm{
		Label: "stores.gog.label", Hint: "stores.gog.hint", Invalid: "stores.gog.invalid", SignedOut: "stores.gog.gone",
		Privacy: "https://www.gog.com/account/settings/privacy", Shown: true,
	}
}
