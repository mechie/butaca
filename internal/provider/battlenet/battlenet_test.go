package battlenet

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/storesync"
)

var _ storesync.File = Library{}

func fixture(t testing.TB, name string) string {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// show is a game per line: ID, name and the day last played.
func show(games []storesync.Game) string {
	var lines []string
	for _, g := range games {
		day := "-"
		if !g.LastPlayed.IsZero() {
			day = g.LastPlayed.Format(time.DateOnly)
		}
		lines = append(lines, g.ID+" | "+g.Name+" | "+day)
	}
	return strings.Join(lines, "\n")
}

const modern = `5730135 | World of Warcraft | 2023-11-14
17459 | Diablo III | -
1465140039 | Hearthstone | 2022-04-15
1514689875 | Lantern & Harbor | -`

const classics = `classic:d2 | Diablo II | -
classic:d2x | Diablo II: Lord of Destruction | -
classic:w3 | Warcraft III: Reign of Chaos | -`

func TestService(t *testing.T) {
	if s := (Library{}).Service(); s != "battlenet" {
		t.Errorf("Service() = %q", s)
	}
}

// However the pages were copied or saved, they hold the same games.
func TestReadForms(t *testing.T) {
	games, old := fixture(t, "games-and-subs.json"), fixture(t, "classic-games.json")
	pretty := func(s string) string {
		var b bytes.Buffer
		if err := json.Indent(&b, []byte(s), "", "  "); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}
	both := modern + "\n" + classics
	for name, tt := range map[string]struct{ in, want string }{
		"as answered":     {games, modern},
		"pretty":          {pretty(games), modern},
		"Windows lines":   {strings.ReplaceAll(pretty(games), "\n", "\r\n"), modern},
		"byte order mark": {"\ufeff" + games, modern},
		"both":            {games + old, both},
		"both reversed":   {old + "\n\n" + games, both},
		"both pretty":     {pretty(games) + pretty(old), both},
		"the same twice":  {games + games, modern},
		"junk around":     {"Pretty-print\n{ \"a\": [ " + games + "\n}]] and { then " + old + " bye", both},
		"saved page": {`<html><head><meta name="color-scheme" content="light dark"></head><body><pre>` +
			html.EscapeString(games) + `</pre></body></html>`, modern},
		"saved page, spaces as entities": {`<html><body><pre>` +
			strings.ReplaceAll(html.EscapeString(games), "\u00a0", "&nbsp;") + `</pre></body></html>`, modern},
		"classic alone": {old, classics},
		"no games":      {`{"gameAccounts":[]}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Library{}.Read([]byte(tt.in))
			if err != nil {
				t.Fatal(err)
			}
			if show(got) != tt.want {
				t.Errorf("got\n%s\nwant\n%s", show(got), tt.want)
			}
		})
	}
}

func TestReadRefuses(t *testing.T) {
	games := fixture(t, "games-and-subs.json")
	for name, tt := range map[string]struct{ in, says string }{
		"nothing":         {"", "no Battle.net games"},
		"other text":      {"hello", "no Battle.net games"},
		"other JSON":      {`{"games":[{"name":"WoW1"}]}`, "no Battle.net games"},
		"signed-out JSON": {`{"authenticated":false,"loginUri":"/login"}`, "no Battle.net games"},
		"signed-out page": {`<!doctype html><html><head><title>Battle.net</title></head><body></body></html>`, "signed out"},
		"cut short":       {games[:len(games)/2], "cut short"},
		"no list":         {`{"gameAccounts":{"WoW1":1}}`, "not a list"},
		"cut classic":     {games + `{"classicGames":[{"localizedGameName":"WoW1"`, "cut short"},
		"null games":      {`{"gameAccounts":null}`, "not a list"},
		"null classics":   {games + `{"classicGames":null}`, "not a list"},
		"nameless":        {`{"gameAccounts":[` + row(`{"gameAccountName":"WoW1"}`) + `]}`, "no ID or name"},
		"a null game":     {`{"gameAccounts":[null]}`, "without its titleId"},
		"a field gone":    {strings.ReplaceAll(games, "gameAccountStatus", "status"), "without its gameAccountStatus"},
		"another gone":    {strings.ReplaceAll(games, "gameAccountRegion", "region"), "without its gameAccountRegion"},
		"one signed out": {`<html><body><pre>` + html.EscapeString(games) + `</pre></body></html><!doctype html><html><head></head><body>Sign in</body></html>`,
			"beside another"},
		"one signed out, first": {`<!doctype html><html lang="en"><body>Sign in</body></html>` + games, "beside another"},
		"cut classic alone":     {`{"classicGames":[{"cdKeys":["WoW1"`, "cut short"},
		"nameless old":          {`{"gameAccounts":[],"classicGames":[{"cdKeys":["WoW1"]}]}`, "no name"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Library{}.Read([]byte(tt.in))
			if !errors.Is(err, storesync.ErrInput) || got != nil {
				t.Fatalf("Read = %v, %v", got, err)
			}
			if !strings.Contains(err.Error(), tt.says) {
				t.Errorf("%q doesn't say %q", err, tt.says)
			}
			if strings.Contains(err.Error(), "WoW1") {
				t.Errorf("%q quotes the input", err)
			}
		})
	}
}

// row is a game account with every field the site gives, null but for those
// in fields.
func row(fields string) string {
	all := map[string]any{titleID: nil, gameName: nil, status: nil, region: nil, lastPlayed: nil}
	if err := json.Unmarshal([]byte(fields), &all); err != nil {
		panic(err)
	}
	b, err := json.Marshal(all)
	if err != nil {
		panic(err)
	}
	return string(b)
}

func TestAccounts(t *testing.T) {
	for name, tt := range map[string]struct{ rows, want string }{
		"trial":             {`{"titleId":5730135,"gameAccountStatus":"Trial","lastPlayedDateMillis":1700000000000}`, ""},
		"trial and bought":  {`{"titleId":5730135,"gameAccountStatus":"Trial"},{"titleId":5730135,"gameAccountStatus":"Good"}`, "5730135 | World of Warcraft | -"},
		"suspended":         {`{"titleId":4613486,"gameAccountStatus":"Suspended"}`, "4613486 | Diablo IV | -"},
		"odd status":        {`{"titleId":4613486,"gameAccountStatus":7}`, "4613486 | Diablo IV | -"},
		"free, unplayed":    {`{"titleId":5272175,"gameAccountStatus":"Good","lastPlayedDateMillis":null}`, ""},
		"free, played":      {`{"titleId":5272175,"gameAccountStatus":"Good","lastPlayedDateMillis":1700000000000}`, "5272175 | Overwatch | 2023-11-14"},
		"free, started":     {`{"titleId":5272175,"gameAccountStatus":"Good","gameAccountRegion":"EU"}`, "5272175 | Overwatch | -"},
		"free, no region":   {`{"titleId":5272175,"gameAccountStatus":"Good","gameAccountRegion":""}`, ""},
		"trial, started":    {`{"titleId":5730135,"gameAccountStatus":"Trial","gameAccountRegion":"US"}`, ""},
		"free by status":    {`{"titleId":99,"localizedGameName":"Lantern","gameAccountStatus":"Free"}`, ""},
		"moved away":        {`{"titleId":1146311730,"localizedGameName":"Destiny 2","lastPlayedDateMillis":1700000000000}`, ""},
		"Warzone or not":    {`{"titleId":1329875278,"localizedGameName":"Call of Duty: Modern Warfare","gameAccountStatus":"Good","lastPlayedDateMillis":1700000000000}`, ""},
		"translated":        {`{"titleId":1146246220,"localizedGameName":"디아블로"}`, "1146246220 | Diablo | -"},
		"ID as text":        {`{"titleId":"17459"}`, "17459 | Diablo III | -"},
		"no ID":             {`{"localizedGameName":"Lantern® &\u00a0 Harbor"}`, "name:lantern-and-harbor | Lantern & Harbor | -"},
		"no ID, bad ID":     {`{"titleId":-4,"localizedGameName":"Lantern"}`, "name:lantern | Lantern | -"},
		"no ID, zero":       {`{"titleId":0,"localizedGameName":"Lantern"}`, "name:lantern | Lantern | -"},
		"unknown, nameless": {`{"titleId":99}`, ""},
		"beta":              {`{"titleId":99,"localizedGameName":"Lantern Beta"}`, ""},
		"test realm":        {`{"titleId":99,"localizedGameName":"Lantern Public Test Realm"}`, ""},
		"only sounds beta":  {`{"titleId":99,"localizedGameName":"Betamax Demolition"}`, "99 | Betamax Demolition | -"},
		"later play last":   {`{"titleId":17459,"lastPlayedDateMillis":1600000000000},{"titleId":17459,"lastPlayedDateMillis":1700000000000}`, "17459 | Diablo III | 2023-11-14"},
		"later play first":  {`{"titleId":17459,"lastPlayedDateMillis":1700000000000},{"titleId":17459,"lastPlayedDateMillis":1600000000000}`, "17459 | Diablo III | 2023-11-14"},
		"played in 1970":    {`{"titleId":17459,"lastPlayedDateMillis":1}`, "17459 | Diablo III | -"},
		"first day taken":   {`{"titleId":17459,"lastPlayedDateMillis":946684800000}`, "17459 | Diablo III | 2000-01-01"},
		"last day taken":    {`{"titleId":17459,"lastPlayedDateMillis":4102444799999}`, "17459 | Diablo III | 2099-12-31"},
		"next century":      {`{"titleId":17459,"lastPlayedDateMillis":4102444800000}`, "17459 | Diablo III | -"},
	} {
		t.Run(name, func(t *testing.T) {
			var rows []json.RawMessage
			if err := json.Unmarshal([]byte("["+tt.rows+"]"), &rows); err != nil {
				t.Fatal(err)
			}
			var whole []string
			for _, r := range rows {
				whole = append(whole, row(string(r)))
			}
			got, err := Library{}.Read([]byte(`{"gameAccounts":[` + strings.Join(whole, ",") + `]}`))
			if err != nil {
				t.Fatal(err)
			}
			if show(got) != tt.want {
				t.Errorf("got\n%s\nwant\n%s", show(got), tt.want)
			}
		})
	}
}

func TestClassics(t *testing.T) {
	row := func(name, icon string) string {
		return fmt.Sprintf(`{"localizedGameName":%q,"regionalGameFranchiseIconFilename":%q}`, name, icon)
	}
	const d2, d2x = "classic:d2 | Diablo II | -", "classic:d2x | Diablo II: Lord of Destruction | -"
	for name, tt := range map[string]struct {
		rows []string
		want string
	}{
		"two copies":           {[]string{row("Diablo® II", "diablo-ii.svg"), row("Diablo II", "diablo-ii.svg")}, d2},
		"expansion alone":      {[]string{row("Diablo II: Lord of Destruction", "diablo-ii.svg")}, d2x},
		"translated":           {[]string{row("디아블로 II", "diablo-ii.svg"), row("파괴의 군주", "diablo-ii.svg")}, d2 + "\n" + d2x},
		"by icon, nameless":    {[]string{row("", "Diablo-II.png")}, d2},
		"by name":              {[]string{row("Diablo® II", "")}, d2},
		"Diablo III's icon":    {[]string{row("Lantern", "diablo-iii.svg")}, "classic:lantern | Lantern | -"},
		"Diablo III's name":    {[]string{row("Diablo III", "")}, "classic:diablo-iii | Diablo III | -"},
		"Warcraft III":         {[]string{row("Warcraft III", "warcraft-iii-reforged.svg"), row("The Frozen Throne", "warcraft-iii.svg")}, "classic:w3 | Warcraft III: Reign of Chaos | -\nclassic:w3x | Warcraft III: The Frozen Throne | -"},
		"StarCraft Anthology":  {[]string{row("StarCraft® Anthology", "starcraft.svg"), row("StarCraft", "")}, "classic:starcraft | StarCraft | -"},
		"Warcraft III twice":   {[]string{row("Warcraft III", "warcraft-iii.svg"), row("Warcraft III: Reign of Chaos", "warcraft-iii.svg")}, "classic:w3 | Warcraft III: Reign of Chaos | -"},
		"a name of only signs": {[]string{row("???", "")}, "classic:??? | ??? | -"},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := Library{}.Read([]byte(`{"gameAccounts":[],"classicGames":[` + strings.Join(tt.rows, ",") + `]}`))
			if err != nil {
				t.Fatal(err)
			}
			if show(got) != tt.want {
				t.Errorf("got\n%s\nwant\n%s", show(got), tt.want)
			}
		})
	}
}

// One list naming a game twice has its expansion; two lists may each name
// it in their own language.
func TestClassicsInTwoLanguages(t *testing.T) {
	list := func(name string) string {
		return fmt.Sprintf(`{"classicGames":[{"localizedGameName":%q,"regionalGameFranchiseIconFilename":"diablo-ii.svg"}]}`, name)
	}
	got, err := Library{}.Read([]byte(list("Diablo II") + list("디아블로 II")))
	if want := "classic:d2 | Diablo II | -"; err != nil || show(got) != want {
		t.Errorf("got %s, %v, want %s", show(got), err, want)
	}
}

func TestCodes(t *testing.T) {
	for id, name := range map[int64]string{
		5730135: "World of Warcraft", 17459: "Diablo III", 21297: "StarCraft",
		1146246220: "Diablo", 1463898673: "Warcraft: Orcs & Humans", 1462911566: "Warcraft II: Tides of Darkness",
	} {
		if known[id].name != name {
			t.Errorf("%d is %q, want %q", id, known[id].name, name)
		}
	}
}

// A name says which game it is only to someone reading it: IGDB has two
// called Overwatch, and several called Diablo.
func TestIGDB(t *testing.T) {
	seen := map[int64]string{}
	for id, k := range known {
		if k.skip {
			continue
		}
		if k.igdb == 0 || k.name == "" || seen[k.igdb] != "" {
			t.Errorf("%d: %+v, and %q", id, k, seen[k.igdb])
		}
		seen[k.igdb] = k.name
	}
	got, err := Library{}.Read([]byte(fixture(t, "games-and-subs.json") + fixture(t, "classic-games.json") +
		`{"classicGames":[{"localizedGameName":"StarCraft"},{"localizedGameName":"StarCraft Anthology"},{"localizedGameName":"Frozen Throne","regionalGameFranchiseIconFilename":"warcraft-iii.svg"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	ids := map[string]int64{}
	for _, g := range got {
		ids[g.Name] = g.IGDBID
	}
	want := map[string]int64{
		"World of Warcraft": 123, "Diablo III": 120, "Hearthstone": 1279, "Lantern & Harbor": 0,
		"Diablo II": 126, "Diablo II: Lord of Destruction": 246, "Warcraft III: Reign of Chaos": 132, "Warcraft III: The Frozen Throne": 133, "StarCraft": 230,
	}
	if !maps.Equal(ids, want) {
		t.Errorf("got %v, want %v", ids, want)
	}
}

func TestClean(t *testing.T) {
	long := strings.Repeat("é", maxName)
	for in, want := range map[string]string{
		" Lantern\n\t®  Harbor™ ": "Lantern Harbor",
		"Lan\u202etern\x00":       "Lantern",
		long + "é":                long,
	} {
		if got := clean(in); got != want {
			t.Errorf("clean(%q) = %q", in, got)
		}
	}
}

// Whatever is brought, Read refuses it as input or lists games that are
// whole and listed once.
func FuzzRead(f *testing.F) {
	games, old := fixture(f, "games-and-subs.json"), fixture(f, "classic-games.json")
	for _, s := range []string{
		"", games, old, games + old, "\ufeff" + games, `<pre>{&quot;gameAccounts&quot;:[]}</pre>`,
		`{"gameAccounts":[{"titleId":1e3,"localizedGameName":"\ud800"}]}`, `"gameAccounts":[{"gameAccounts":[`,
		`{"gameAccounts":[{"titleId":99,"localizedGameName":"a","lastPlayedDateMillis":9223372036854775807}]}`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, in []byte) {
		got, err := Library{}.Read(in)
		if err != nil {
			if !errors.Is(err, storesync.ErrInput) || got != nil {
				t.Fatalf("Read = %v, %v", got, err)
			}
			return
		}
		var ids []string
		for _, g := range got {
			ids = append(ids, g.ID)
			if g.ID == "" || g.Name == "" || !utf8.ValidString(g.ID+g.Name) || utf8.RuneCountInString(g.Name) > maxName {
				t.Errorf("game %+v", g)
			}
			if y := g.LastPlayed.Year(); !g.LastPlayed.IsZero() && (y < 2000 || y > 2099) {
				t.Errorf("%q last played %v", g.Name, g.LastPlayed)
			}
		}
		slices.Sort(ids)
		if len(slices.Compact(ids)) != len(got) {
			t.Errorf("listed twice: %v", got)
		}
	})
}
