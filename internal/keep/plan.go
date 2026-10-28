package keep

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// A Plan is what the import makes of an extraction, before anything is
// matched or written: one PlanWork per item key, with the passes, dated
// sightings and plays its appearances add up to, and the fate of every
// line (for the reconciliation report).
type Plan struct {
	Works []PlanWork `json:"works"`
	Lines []LineFate `json:"lines"`
}

// PlanWork is one work and the user's history with it.
type PlanWork struct {
	Key          string         `json:"key"`
	Type         string         `json:"type"`
	Title        string         `json:"title"`
	AltTitles    []string       `json:"alt_titles,omitempty"`
	Year         int            `json:"year,omitempty"`
	Creator      string         `json:"creator,omitempty"`
	Series       string         `json:"series,omitempty"`
	SeriesIndex  float64        `json:"series_index,omitempty"`
	Links        []string       `json:"links,omitempty"`
	Seasons      int            `json:"seasons,omitempty"`       // shows: the highest season a line names
	SeasonTitles map[int]string `json:"season_titles,omitempty"` // shows: a season's own name, by number
	Anime        bool           `json:"anime,omitempty"`
	Backlog      bool           `json:"backlog,omitempty"`      // listed, never started
	BacklogOrder [2]int         `json:"backlog_order,omitzero"` // year and index of the last listing: the latest list's order is the backlog's
	Recommenders []Rec          `json:"recommenders,omitempty"`
	Notes        string         `json:"notes,omitempty"` // from lines that started no pass
	Passes       []PlanPass     `json:"passes,omitempty"`
	Plays        []PlanPlay     `json:"plays,omitempty"`
	Uncertain    bool           `json:"uncertain,omitempty"`
	Doubts       []string       `json:"doubts,omitempty"` // "<ref>: <doubt>"
	Refs         []string       `json:"refs"`             // every line that fed it, in list order
}

// PlanPass is one pass, built from consecutive appearances of a season
// (or the whole work) and thread.
type PlanPass struct {
	Season     int        `json:"season,omitempty"`
	Thread     string     `json:"thread,omitempty"`
	Status     string     `json:"status"` // in_progress, paused, done, dropped
	Ongoing    bool       `json:"ongoing,omitempty"`
	Repeat     bool       `json:"repeat,omitempty"`
	Started    string     `json:"started,omitempty"` // a year
	Finished   string     `json:"finished,omitempty"`
	Companions []string   `json:"companions,omitempty"`
	Format     string     `json:"format,omitempty"`
	Platform   string     `json:"platform,omitempty"`
	Completion string     `json:"completion,omitempty"`
	Hours      float64    `json:"hours,omitempty"`
	Progress   string     `json:"progress,omitempty"`
	Notes      string     `json:"notes,omitempty"`
	Seen       []Sighting `json:"seen"`  // one activity row each
	Ref        string     `json:"ref"`   // the line that opened it
	Order      int        `json:"order"` // index of its last line in its list: checked lines are roughly in finishing order
}

// Sighting is a year a pass was on a list as started or finished: an
// activity row, which is how Keep recorded what was touched when.
type Sighting struct {
	Year int    `json:"year"`
	Ref  string `json:"ref"`
}

// PlanPlay is a board game play and the line it came from.
type PlanPlay struct {
	Play
	Ref string `json:"ref"`
}

// LineFate is what became of one line.
type LineFate struct {
	Ref  string   `json:"ref"`
	Skip string   `json:"skip,omitempty"`
	Keys []string `json:"keys,omitempty"`
}

// appearance is one item on one line.
type appearance struct {
	Item
	line Line
}

// statusRank orders statuses within one year: a list mentioning a season
// twice counts as its furthest state.
var statusRank = map[string]int{"listed": 0, "started": 1, "done": 2, "dropped": 2}

// Assemble turns checked extraction records into a plan. The rules (see
// docs/decisions.md, "Keep-import rules"):
//   - a season (or the whole work) and thread is followed year by year;
//     started appearances in a row are one pass, from the first one's year;
//   - a checked line finishes the open pass (or is a pass finished that
//     year, start unknown); after it, a new appearance is a new pass;
//   - a pass still open at the end is in progress if it's started on the
//     kind's latest list, and paused otherwise (each new list dropped the
//     tildes, so plain on a later list means untouched that year);
//   - every started or finished appearance is a sighting (activity row);
//   - a work with no passes and a listed line is on the backlog, and so is
//     a finished one listed again on a later year's list (to rewatch).
//
// recs must have passed Check against lines.
func Assemble(lines []Line, recs []Extracted) Plan {
	byRef := make(map[string]Line, len(lines))
	latest := map[string]int{}
	for _, l := range lines {
		byRef[l.Ref] = l
		latest[l.Kind] = max(latest[l.Kind], l.Year)
	}
	var plan Plan
	apps := map[string][]appearance{}
	var keys []string
	for _, e := range recs {
		fate := LineFate{Ref: e.Ref, Skip: e.Skip}
		for _, it := range e.Items {
			if _, ok := apps[it.Key]; !ok {
				keys = append(keys, it.Key)
			}
			apps[it.Key] = append(apps[it.Key], appearance{it, byRef[e.Ref]})
			if !slices.Contains(fate.Keys, it.Key) {
				fate.Keys = append(fate.Keys, it.Key)
			}
		}
		plan.Lines = append(plan.Lines, fate)
	}
	for _, k := range keys {
		as := apps[k]
		slices.SortStableFunc(as, func(a, b appearance) int {
			return cmp.Or(cmp.Compare(a.line.Year, b.line.Year), cmp.Compare(a.line.Index, b.line.Index))
		})
		plan.Works = append(plan.Works, assembleWork(as, latest[as[0].line.Kind]))
	}
	slices.SortFunc(plan.Works, func(a, b PlanWork) int { return cmp.Compare(a.Key, b.Key) })
	return plan
}

func assembleWork(as []appearance, latest int) PlanWork {
	first := as[0]
	w := PlanWork{Key: first.Key, Type: first.Type, Title: first.Title}
	var notes []string
	for _, a := range as {
		if a.Title != w.Title {
			w.Doubts = append(w.Doubts, fmt.Sprintf("%s: also titled %q", a.line.Ref, a.Title))
		}
		for _, t := range append([]string{a.Title}, a.AltTitles...) {
			if t != w.Title && !slices.Contains(w.AltTitles, t) {
				w.AltTitles = append(w.AltTitles, t)
			}
		}
		w.Year = cmp.Or(w.Year, a.Year)
		w.Creator = cmp.Or(w.Creator, a.Creator)
		w.Series = cmp.Or(w.Series, a.Series)
		w.SeriesIndex = cmp.Or(w.SeriesIndex, a.SeriesIndex)
		for _, u := range a.Links {
			if !slices.Contains(w.Links, u) {
				w.Links = append(w.Links, u)
			}
		}
		w.Seasons = max(w.Seasons, a.Season)
		if a.SeasonTitle != "" && w.SeasonTitles[a.Season] == "" {
			if w.SeasonTitles == nil {
				w.SeasonTitles = map[int]string{}
			}
			w.SeasonTitles[a.Season] = a.SeasonTitle
		}
		w.Anime = w.Anime || a.Anime
		w.Uncertain = w.Uncertain || a.Uncertain
		for _, r := range a.Recommenders {
			if !slices.Contains(w.Recommenders, r) {
				w.Recommenders = append(w.Recommenders, r)
			}
		}
		if a.Doubts != "" {
			w.Doubts = append(w.Doubts, a.line.Ref+": "+a.Doubts)
		}
		if !slices.Contains(w.Refs, a.line.Ref) {
			w.Refs = append(w.Refs, a.line.Ref)
		}
		for _, p := range a.Plays {
			w.Plays = append(w.Plays, PlanPlay{Play: p, Ref: a.line.Ref})
		}
		if a.Status == "listed" {
			w.BacklogOrder = [2]int{a.line.Year, a.line.Index}
			notes = addNote(notes, a.Notes)
		}
	}

	// Passes, per season and thread, in order of first appearance.
	type unit struct {
		season int
		thread string
	}
	var units []unit
	byUnit := map[unit][]appearance{}
	for _, a := range as {
		if a.Status == "" {
			continue // a board game's plays
		}
		u := unit{a.Season, a.Thread}
		if _, ok := byUnit[u]; !ok {
			units = append(units, u)
		}
		byUnit[u] = append(byUnit[u], a)
	}
	for _, u := range units {
		w.Passes = append(w.Passes, assemblePasses(byUnit[u], latest)...)
	}
	// On the backlog: listed and never started, or listed on a later
	// year's list than every pass's end (a rewatch to come).
	w.Backlog = len(w.Plays) == 0 && w.BacklogOrder != [2]int{}
	for _, p := range w.Passes {
		if p.Status == "in_progress" || p.Status == "paused" || p.Seen[len(p.Seen)-1].Year >= w.BacklogOrder[0] {
			w.Backlog = false
		}
	}
	if !w.Backlog {
		w.BacklogOrder = [2]int{}
	}
	w.Notes = strings.Join(notes, "; ")
	return w
}

// assemblePasses follows one season and thread through the years.
func assemblePasses(as []appearance, latest int) []PlanPass {
	// One state per year: the furthest the lists of that year got.
	var years [][]appearance
	for _, a := range as {
		if n := len(years); n > 0 && years[n-1][0].line.Year == a.line.Year {
			years[n-1] = append(years[n-1], a)
		} else {
			years = append(years, []appearance{a})
		}
	}
	var out []PlanPass
	var open *PlanPass
	lastStarted := 0
	for _, ys := range years {
		year := ys[0].line.Year
		state := ys[0]
		for _, a := range ys[1:] {
			if statusRank[a.Status] > statusRank[state.Status] {
				state = a
			}
		}
		if state.Status == "listed" {
			continue
		}
		if open == nil {
			open = &PlanPass{Ref: state.line.Ref, Season: state.Season, Thread: state.Thread}
			if state.Status == "started" {
				open.Started = strconv.Itoa(year)
			}
		}
		for _, a := range ys {
			if a.Status != "listed" {
				merge(open, a)
			}
		}
		open.Seen = append(open.Seen, Sighting{Year: year, Ref: state.line.Ref})
		open.Order = state.line.Index
		switch state.Status {
		case "started":
			lastStarted = year
			open.Ongoing = open.Ongoing || state.Ongoing
		case "done", "dropped":
			open.Status = state.Status
			open.Finished = strconv.Itoa(year)
			open.Ongoing = false
			out = append(out, *open)
			open = nil
		}
	}
	if open != nil {
		open.Status = "paused"
		if lastStarted == latest {
			open.Status = "in_progress"
		} else {
			open.Ongoing = false
		}
		out = append(out, *open)
	}
	return out
}

// merge adds an appearance's details to a pass; later lines win for
// single values.
func merge(p *PlanPass, a appearance) {
	for _, c := range a.Companions {
		if !slices.Contains(p.Companions, c) {
			p.Companions = append(p.Companions, c)
		}
	}
	p.Repeat = p.Repeat || a.Repeat
	p.Format = cmp.Or(a.Format, p.Format)
	p.Platform = cmp.Or(a.Platform, p.Platform)
	p.Completion = cmp.Or(a.Completion, p.Completion)
	p.Progress = cmp.Or(a.Progress, p.Progress)
	p.Hours = max(p.Hours, a.Hours)
	if a.Notes != "" && !strings.Contains(p.Notes, a.Notes) {
		p.Notes = strings.TrimPrefix(p.Notes+"; "+a.Notes, "; ")
	}
}

func addNote(notes []string, n string) []string {
	if n == "" || slices.Contains(notes, n) {
		return notes
	}
	return append(notes, n)
}
