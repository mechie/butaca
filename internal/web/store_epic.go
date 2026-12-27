package web

import "github.com/mechie/butaca/internal/provider/epic"

func init() {
	storeForms["epic"] = storeForm{
		Open:    []storeLink{{URL: epic.SignInURL}},
		Label:   "stores.epic.label",
		Hint:    "stores.epic.hint",
		Invalid: "stores.epic.invalid",
	}
}
