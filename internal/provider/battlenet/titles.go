package battlenet

import (
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/storesync"
	"github.com/mechie/butaca/internal/titles"
)

// title is a game as IGDB names it, and its ID there.
type title struct {
	name string
	igdb int64
	// free: having it on the account proves no purchase, so it's listed
	// once started, as Steam's sync lists free games.
	free bool
	// skip: never listed, as it says nothing of what is owned.
	skip bool
}

// known are the games by titleId, whose bytes spell the program's code
// ("WoW" is 5730135). The site's names follow the account's language, and
// differ from IGDB's in places.
var known = map[int64]title{
	code("ANBS"): {name: "Diablo Immortal", igdb: 111651, free: true},
	code("AQUA"): {name: "Avowed", igdb: 135994},
	code("ARIS"): {name: "Doom: The Dark Ages", igdb: 302704},
	code("ARK"):  {name: "The Outer Worlds 2", igdb: 152246},
	// The one app every Call of Duty since 2022 starts from, Warzone
	// included: which of them were bought it doesn't say.
	code("AUKS"): {name: "Call of Duty: Warzone", igdb: 217815, free: true},
	code("D3"):   {name: "Diablo III", igdb: 120},
	code("DRTL"): {name: "Diablo", igdb: 125},
	code("DST2"): {skip: true}, // Destiny 2, on Steam since 2019
	code("FORE"): {name: "Call of Duty: Vanguard", igdb: 165067},
	code("Fen"):  {name: "Diablo IV", igdb: 125165},
	code("GRY"):  {name: "Warcraft Rumble", igdb: 199925, free: true},
	code("Hero"): {name: "Heroes of the Storm", igdb: 7313, free: true},
	code("LAZR"): {name: "Call of Duty: Modern Warfare 2 Campaign Remastered", igdb: 95062},
	code("LBRA"): {name: "Tony Hawk's Pro Skater 3+4", igdb: 334243},
	// Modern Warfare (2019), or only the free Warzone that ran in it.
	code("ODIN"): {skip: true},
	code("OSI"):  {name: "Diablo II: Resurrected", igdb: 142803},
	code("Pro"):  {name: "Overwatch", igdb: 125174, free: true},
	code("RTRO"): {name: "Blizzard Arcade Collection", igdb: 143737},
	// Free since 2017, and the same whether Remastered was bought or not.
	code("S1"):   {name: "StarCraft", igdb: 230, free: true},
	code("S2"):   {name: "StarCraft II: Wings of Liberty", igdb: 239, free: true},
	code("SCOR"): {name: "Sea of Thieves", igdb: 11137},
	code("VIPR"): {name: "Call of Duty: Black Ops 4", igdb: 83727},
	code("W1R"):  {name: "Warcraft I: Remastered", igdb: 322108},
	code("W2BN"): {name: "Warcraft II: Tides of Darkness", igdb: 130},
	code("W2R"):  {name: "Warcraft II: Remastered", igdb: 322109},
	code("W3"):   {name: "Warcraft III: Reforged", igdb: 111650},
	code("WAR1"): {name: "Warcraft: Orcs & Humans", igdb: 129},
	code("WLBY"): {name: "Crash Bandicoot 4: It's About Time", igdb: 135254},
	code("WTCG"): {name: "Hearthstone", igdb: 1279, free: true},
	code("WoW"):  {name: "World of Warcraft", igdb: 123},
	code("ZEUS"): {name: "Call of Duty: Black Ops Cold War", igdb: 137001},
}

func code(s string) int64 {
	var n int64
	for _, c := range []byte(s) {
		n = n<<8 | int64(c)
	}
	return n
}

// family is a classic game and its expansion, told apart from others by
// the icon, since the classic list has no IDs.
type family struct {
	icon, prefix    *regexp.Regexp // in the icon's file name; at the start of the folded name
	base, expansion storesync.Game
	expansionName   string // in the expansion's folded name
}

var families = []family{
	{
		icon: regexp.MustCompile(`(^|[^a-z])diablo-ii($|[^a-z])`), prefix: regexp.MustCompile(`^diablo ii( |$)`),
		base:          storesync.Game{ID: "classic:d2", Name: "Diablo II", IGDBID: 126},
		expansion:     storesync.Game{ID: "classic:d2x", Name: "Diablo II: Lord of Destruction", IGDBID: 246},
		expansionName: "lord of destruction",
	},
	{
		icon: regexp.MustCompile(`(^|[^a-z])warcraft-iii($|[^a-z])`), prefix: regexp.MustCompile(`^warcraft iii( |$)`),
		base:          storesync.Game{ID: "classic:w3", Name: "Warcraft III: Reign of Chaos", IGDBID: 132},
		expansion:     storesync.Game{ID: "classic:w3x", Name: "Warcraft III: The Frozen Throne", IGDBID: 133},
		expansionName: "frozen throne",
	},
}

func familyOf(icon, folded string) *family {
	icon = strings.ToLower(icon)
	for i := range families {
		if families[i].icon.MatchString(icon) || families[i].prefix.MatchString(folded) {
			return &families[i]
		}
	}
	return nil
}

// slug makes an ID of a name, for what the site gives none.
func slug(name string) string {
	if s := strings.Join(strings.Fields(titles.Plain(name)), "-"); s != "" {
		return s
	}
	return name
}
