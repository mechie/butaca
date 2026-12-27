// Package battlenet reads the games of a Battle.net account from what its
// own site answers a signed-in browser. No API for other programs lists
// them, and the site's session is as good as the account, so the user opens
// the pages and brings what they show.
package battlenet

import (
	"bytes"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/mechie/butaca/internal/storesync"
	"github.com/mechie/butaca/internal/titles"
	"golang.org/x/text/encoding"
	xunicode "golang.org/x/text/encoding/unicode"
	"golang.org/x/text/transform"
)

// The account's page, and those to bring, for a browser signed in to
// Battle.net.
const (
	AccountURL = "https://account.battle.net/"
	GamesURL   = "https://account.battle.net/api/games-and-subs"
	ClassicURL = "https://account.battle.net/api/classic-games"
)

// Library is a storesync.File.
type Library struct{}

func (Library) Service() string { return "battlenet" }

// account is a game account: one of a game's, by region or licence. The
// site gives each every field, if only as null.
type account map[string]any

const (
	titleID    = "titleId"
	gameName   = "localizedGameName"
	status     = "gameAccountStatus"
	region     = "gameAccountRegion" // null for a licence that no account was made with
	lastPlayed = "lastPlayedDateMillis"
)

// classic is a game registered by its CD key. The keys come too, in
// cdKeys, and stay unread.
type classic struct {
	Name any `json:"localizedGameName"`
	Icon any `json:"regionalGameFranchiseIconFilename"`
}

var (
	listKey    = regexp.MustCompile(`"(gameAccounts|classicGames)"\s*:`)
	page       = regexp.MustCompile(`(?i)<(!doctype|html|body|pre)[\s>]`)
	wholePage  = regexp.MustCompile(`(?is)<html[\s>].*?(</html>|$)`)
	unreleased = regexp.MustCompile(`(?i)\b(beta|ptr|demo|(public|technical) test( (realm|region))?)$`)
)

// Read lists the games in either page or both, one after the other, with
// anything around them.
func (Library) Read(data []byte) ([]storesync.Game, error) {
	accounts, classics, err := lists(text(data))
	if err != nil {
		return nil, err
	}
	var l library
	for _, a := range accounts {
		if err := l.addAccount(a); err != nil {
			return nil, err
		}
	}
	if err := l.addClassics(classics); err != nil {
		return nil, err
	}
	return l.games, nil
}

// text is data as UTF-8, whatever byte order mark it starts with, out of
// the HTML a browser may save it in.
func text(data []byte) []byte {
	out, _, err := transform.Bytes(xunicode.BOMOverride(encoding.Nop.NewDecoder()), data)
	if err != nil {
		out = data
	}
	out = bytes.ToValidUTF8(out, []byte("\uFFFD"))
	if page.Match(out) {
		out = []byte(html.UnescapeString(string(out)))
	}
	return out
}

// lists finds the pages' lists by their keys, which takes any text around
// them, or between them.
func lists(data []byte) ([]account, []classic, error) {
	var accounts []account
	var classics []classic
	found := false
	// A page saved without a list, beside one that has its own, is the other
	// one signed out.
	for _, p := range wholePage.FindAll(data, -1) {
		if listKey.Match(data) && !listKey.Match(p) {
			return nil, nil, fmt.Errorf("%w: a page without games beside another", storesync.ErrInput)
		}
	}
	for rest := data; ; {
		at := listKey.FindSubmatchIndex(rest)
		if at == nil {
			break
		}
		key := string(rest[at[2]:at[3]])
		rest = rest[at[1]:]
		dec := json.NewDecoder(bytes.NewReader(rest))
		dec.UseNumber()
		var err error
		null := false
		if key == "gameAccounts" {
			var more []account
			err = dec.Decode(&more)
			accounts, null = append(accounts, more...), more == nil
		} else {
			var more []classic
			err = dec.Decode(&more)
			classics, null = append(classics, more...), more == nil
		}
		if err != nil || null {
			// Without err, which may quote what was brought.
			return nil, nil, fmt.Errorf("%w: Battle.net's %s are cut short or not a list", storesync.ErrInput, key)
		}
		rest, found = rest[dec.InputOffset():], true
	}
	switch {
	case found:
		return accounts, classics, nil
	case page.Match(data):
		return nil, nil, fmt.Errorf("%w: a page without games, as Battle.net shows when signed out", storesync.ErrInput)
	}
	return nil, nil, fmt.Errorf("%w: no Battle.net games in it", storesync.ErrInput)
}

type library struct {
	games []storesync.Game
	at    map[string]int // in games, by ID
}

func (l *library) add(g storesync.Game) {
	if i, ok := l.at[g.ID]; ok {
		if g.LastPlayed.After(l.games[i].LastPlayed) {
			l.games[i].LastPlayed = g.LastPlayed
		}
		return
	}
	if l.at == nil {
		l.at = map[string]int{}
	}
	l.at[g.ID] = len(l.games)
	l.games = append(l.games, g)
}

func (l *library) addAccount(a account) error {
	for _, field := range []string{titleID, gameName, status, region, lastPlayed} {
		if _, ok := a[field]; !ok {
			return fmt.Errorf("%w: a Battle.net game without its %s", storesync.ErrInput, field)
		}
	}
	name := clean(a[gameName])
	id, hasID := number(a[titleID])
	if !hasID && name == "" {
		return fmt.Errorf("%w: a Battle.net game with no ID or name", storesync.ErrInput)
	}
	kind, _ := a[status].(string)
	if strings.EqualFold(kind, "Trial") {
		return nil
	}
	g := storesync.Game{ID: "name:" + slug(name), Name: name, LastPlayed: played(a[lastPlayed])}
	if hasID {
		g.ID = strconv.FormatInt(id, 10)
	}
	t, ok := known[id]
	switch {
	case ok:
		g.Name, g.IGDBID = t.name, t.igdb
	case name == "" || unreleased.MatchString(name):
		return nil
	}
	// The site leaves out when some played games were last played.
	place, _ := a[region].(string)
	started := place != "" || !g.LastPlayed.IsZero()
	free := t.free || strings.EqualFold(kind, "Free")
	if t.skip || free && !started {
		return nil
	}
	l.add(g)
	return nil
}

func (l *library) addClassics(classics []classic) error {
	names := map[*family]map[string]bool{}
	for _, c := range classics {
		name := clean(c.Name)
		icon, _ := c.Icon.(string)
		folded := titles.Plain(name)
		f := familyOf(icon, folded)
		switch {
		case f != nil && strings.Contains(folded, f.expansionName):
			l.add(f.expansion)
		case f != nil:
			if names[f] == nil {
				names[f] = map[string]bool{}
			}
			if strings.HasPrefix(titles.Plain(f.base.Name), folded) {
				folded = "" // its own name, whole, short or missing
			}
			names[f][folded] = true
			l.add(f.base)
			// A second name under one icon is the expansion's, in a
			// language that translates it; a second key repeats the name.
			if len(names[f]) > 1 {
				l.add(f.expansion)
			}
		case name == "":
			return fmt.Errorf("%w: a classic Battle.net game with no name", storesync.ErrInput)
		case folded == "starcraft", folded == "starcraft anthology": // which had Brood War, part of the game since
			l.add(storesync.Game{ID: "classic:starcraft", Name: "StarCraft", IGDBID: 230})
		default:
			l.add(storesync.Game{ID: "classic:" + slug(name), Name: name})
		}
	}
	return nil
}

const maxName = 200 // runes

// clean is a name without its trademark signs, on one line.
func clean(v any) string {
	s, _ := v.(string)
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case strings.ContainsRune("®™©℠", r), !unicode.IsGraphic(r):
			return -1
		}
		return r
	}, s)
	r := []rune(strings.Join(strings.Fields(s), " "))
	return strings.TrimSpace(string(r[:min(len(r), maxName)]))
}

// number reads a positive ID, which the site writes as a number.
func number(v any) (int64, bool) {
	var s string
	switch v := v.(type) {
	case json.Number:
		s = v.String()
	case string:
		s = v
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil && n > 0
}

// played reads a time in milliseconds; zero for null, or outside this
// century.
func played(v any) time.Time {
	ms, ok := number(v)
	t := time.UnixMilli(ms).UTC()
	if !ok || t.Year() < 2000 || t.Year() > 2099 {
		return time.Time{}
	}
	return t
}
