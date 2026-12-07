package wikidata

import "github.com/mechie/butaca/internal/provider"

// Info describes Wikidata to the app: it links works across providers
// (CC0) and is never searched.
var Info = provider.Info{
	ID:      "wikidata",
	Home:    "https://www.wikidata.org/",
	BaseEnv: "BUTACA_WIKIDATA_API_BASE",
}
