package web

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"

	"github.com/mechie/butaca/internal/store"
)

const (
	hourShown   = 30 // minutes, from which a time rounds to an hour
	playedShown = 4  // games in Most played
)

// hoursView is the time spent on video games by platform, and on each by
// store. URL is the library's games, of the year if there is one.
type hoursView struct {
	URL           string
	Year          int // 0: ever
	Minutes       int
	Games, Of     int // games with time known, and all
	Passes, Timed int
	Rest          string // where Steam has the hours of the others
	Platforms     []platformHours
	Top           []store.PlayedGame
}

// Any is whether there's an hour to show.
func (v hoursView) Any() bool { return v.Minutes >= hourShown }

// platformHours is a platform's time; Name "" for none given.
type platformHours struct {
	Name, URL string
	Minutes   int
	Stores    []storeHours
}

// storeHours is a store's time on a platform; Service "" for none given.
type storeHours struct {
	Service string
	Minutes int
}

// addTo adds minutes to the item of list that same finds, or to one more.
func addTo[T any](list []T, same func(T) bool, next T, add func(*T)) []T {
	i := slices.IndexFunc(list, same)
	if i < 0 {
		i = len(list)
		list = append(list, next)
	}
	add(&list[i])
	return list
}

func newHoursView(p store.Played, year int) hoursView {
	v := hoursView{URL: "/library?type=game", Year: year, Minutes: p.Minutes(), Games: len(p.Games), Of: p.Of, Passes: p.Passes, Timed: p.Timed}
	if p.Fillable {
		v.Rest = "/health?show=" + store.HealthPlaytime
	}
	if year != 0 {
		v.URL += fmt.Sprintf("&year_from=%d&year_to=%d", year, year)
	}
	for _, g := range p.Games {
		for _, s := range g.Shares {
			v.Platforms = addTo(v.Platforms, func(x platformHours) bool { return strings.EqualFold(x.Name, s.Platform) }, platformHours{Name: s.Platform}, func(x *platformHours) {
				x.Minutes += s.Minutes
				x.Stores = addTo(x.Stores, func(y storeHours) bool { return y.Service == s.Service }, storeHours{Service: s.Service}, func(y *storeHours) { y.Minutes += s.Minutes })
			})
		}
	}
	v.Platforms = slices.DeleteFunc(v.Platforms, func(x platformHours) bool { return x.Minutes < hourShown })
	slices.SortStableFunc(v.Platforms, func(a, b platformHours) int { return cmp.Compare(b.Minutes, a.Minutes) })
	for i := range v.Platforms {
		x := &v.Platforms[i]
		if x.Name != "" {
			x.URL = v.URL + "&platform=" + url.QueryEscape(x.Name)
		}
		x.Stores = slices.DeleteFunc(x.Stores, func(y storeHours) bool { return y.Minutes < hourShown })
		slices.SortStableFunc(x.Stores, func(a, b storeHours) int { return cmp.Compare(b.Minutes, a.Minutes) })
		if len(x.Stores) == 1 && x.Stores[0].Service == "" {
			x.Stores = nil
		}
	}
	for _, g := range p.Games[:min(playedShown, len(p.Games))] {
		if g.Minutes >= hourShown {
			v.Top = append(v.Top, g)
		}
	}
	return v
}
