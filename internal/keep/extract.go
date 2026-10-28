package keep

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Extracted is what the offline extraction step (step two of the Keep
// migration) says about one Line: the items it describes, or why it
// describes none. Extraction writes one per line ref, as JSON lines; the
// import reads them. Each record describes its line alone: whether an
// item was in progress or paused across years is worked out at import,
// from all of an item's appearances.
type Extracted struct {
	Ref   string `json:"ref"`
	Items []Item `json:"items,omitempty"`
	// Skip says why a line has no items: "template", "summary", "not
	// media", "duplicate" (repeats another line of the same list), or a
	// short free-text reason.
	Skip string `json:"skip,omitempty"`
}

// Item is one work a line mentions, as it appears on that line. A line
// covering several seasons or works ("S1+S2+movie") has one item each.
type Item struct {
	// Key names the work across every line and year it appears on:
	// "<type>:<slug>", e.g. "movie:the-long-orbit". The same work always
	// gets the same key, however a line spells it; a show's seasons share
	// the show's key and differ by Season.
	Key string `json:"key"`
	// Thread tells apart two passes of one work that run side by side
	// (two playthroughs, a solo read and a shared one). Usually empty.
	Thread string `json:"thread,omitempty"`
	Type   string `json:"type"` // a work type: movie, show, book, ...
	// Title is the work's title cleaned for searching: no annotations,
	// typos fixed when certain. For a season, the show's title.
	Title     string   `json:"title"`
	AltTitles []string `json:"alt_titles,omitempty"` // other names the line gives
	Year      int      `json:"year,omitempty"`       // release year, when the line gives one
	Season    int      `json:"season,omitempty"`     // shows: the season as the line numbers it (a hint)
	// SeasonTitle is the season's own name when the line gives one (an
	// arc, "Final Season", "Part 2"): anime seasons are matched by it.
	SeasonTitle string `json:"season_title,omitempty"`
	// Anime marks Japanese animation (shows and films), whose metadata
	// comes from AniList rather than TMDB.
	Anime   bool   `json:"anime,omitempty"`
	Creator string `json:"creator,omitempty"` // author, director, studio, when given
	// Series names the collection a work belongs to (a book series, a
	// trilogy, a franchise), with the work's place in it when known.
	Series      string  `json:"series,omitempty"`
	SeriesIndex float64 `json:"series_index,omitempty"`
	// Links are pages that identify the work (a store, a wiki, a
	// catalogue), for matching and review.
	Links []string `json:"links,omitempty"`
	// Status is this appearance: "done" (finished), "dropped" (given
	// up), "started" (in progress when the list was written) or "listed"
	// (not started: the backlog). Board game plays have none.
	Status  string `json:"status,omitempty"`
	Ongoing bool   `json:"ongoing,omitempty"` // caught up, still releasing
	Repeat  bool   `json:"repeat,omitempty"`  // a rewatch, reread or replay
	// Companions are the people it was consumed with, one alias each as
	// written ("Sam", "dad", a group code); they're resolved at import.
	Companions   []string `json:"companions,omitempty"`
	Recommenders []Rec    `json:"recommenders,omitempty"`
	Format       string   `json:"format,omitempty"`   // audio, ebook, cinema, ...
	Platform     string   `json:"platform,omitempty"` // PC, Switch, ...
	Completion   string   `json:"completion,omitempty"`
	Hours        float64  `json:"hours,omitempty"`
	Progress     string   `json:"progress,omitempty"`  // "vol 7", "ch 12"
	Notes        string   `json:"notes,omitempty"`     // what the line says that has no field: sentiment, context, loans
	Uncertain    bool     `json:"uncertain,omitempty"` // the line itself hedges: "(?)", "or the series?"
	Plays        []Play   `json:"plays,omitempty"`     // board games only
	// Doubts is what extraction wasn't sure of, shown at review.
	Doubts string `json:"doubts,omitempty"`
}

// Rec is a recommendation: by a person (an alias, resolved at import), or
// by something else (a podcast, a festival, a channel) as free text.
type Rec struct {
	Person string `json:"person,omitempty"`
	Text   string `json:"text,omitempty"`
}

// Play is one board game play from a log line.
type Play struct {
	Date    string   `json:"date"`              // YYYY-MM-DD, or YYYY when the line has no date
	Players []string `json:"players,omitempty"` // others at the table, as aliases; empty = not recorded
	Outcome string   `json:"outcome"`           // competitive, coop_win, coop_loss, unfinished
	Won     *bool    `json:"won,omitempty"`     // competitive: whether I won; absent = unknown
	Winners []string `json:"winners,omitempty"` // other winners, as aliases
	Score   *int     `json:"score,omitempty"`   // my points
	Notes   string   `json:"notes,omitempty"`
}

var (
	workTypes = map[string]bool{"movie": true, "show": true, "book": true, "comic": true, "game": true,
		"podcast": true, "live_event": true, "board_game": true, "other": true}
	itemStatuses = map[string]bool{"done": true, "dropped": true, "started": true, "listed": true}
	outcomes     = map[string]bool{"competitive": true, "coop_win": true, "coop_loss": true, "unfinished": true}
	completions  = map[string]bool{"beaten": true, "100%": true, "endless": true}
	keyPattern   = regexp.MustCompile(`^([a-z_]+):[a-z0-9]+(-[a-z0-9]+)*$`)
)

// ReadExtracted reads extraction records, one JSON object per line.
// Unknown fields are refused, so a misspelt field isn't silently lost.
func ReadExtracted(r io.Reader) ([]Extracted, error) {
	dec := json.NewDecoder(r)
	dec.DisallowUnknownFields()
	var out []Extracted
	for {
		var e Extracted
		err := dec.Decode(&e)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, fmt.Errorf("record %d: %w", len(out)+1, err)
		}
		out = append(out, e)
	}
}

// Check validates records against the lines they describe. Every line
// needs exactly one record and every record a line; the problems found
// are returned in order, none if the extraction is complete and valid.
func Check(lines []Line, recs []Extracted) []string {
	var probs []string
	byRef := make(map[string]Line, len(lines))
	for _, l := range lines {
		byRef[l.Ref] = l
	}
	seen := map[string]bool{}
	for i, e := range recs {
		at := fmt.Sprintf("record %d (%s)", i+1, e.Ref)
		l, ok := byRef[e.Ref]
		switch {
		case !ok:
			probs = append(probs, at+": no such line")
			continue
		case seen[e.Ref]:
			probs = append(probs, at+": second record for this line")
			continue
		}
		seen[e.Ref] = true
		if (len(e.Items) == 0) == (e.Skip == "") {
			probs = append(probs, at+": needs either items or a skip reason")
		}
		for j, it := range e.Items {
			for _, p := range checkItem(l, it) {
				probs = append(probs, fmt.Sprintf("%s item %d: %s", at, j+1, p))
			}
		}
	}
	for _, l := range lines {
		if !seen[l.Ref] {
			probs = append(probs, fmt.Sprintf("line %s (%q): no record", l.Ref, l.Text))
		}
	}
	return probs
}

func checkItem(l Line, it Item) []string {
	var probs []string
	bad := func(format string, args ...any) { probs = append(probs, fmt.Sprintf(format, args...)) }
	if !workTypes[it.Type] {
		bad("type %q isn't a work type", it.Type)
	}
	if m := keyPattern.FindStringSubmatch(it.Key); m == nil {
		bad("key %q isn't <type>:<lowercase-slug>", it.Key)
	} else if m[1] != it.Type {
		bad("key %q doesn't start with its type %q", it.Key, it.Type)
	}
	if strings.TrimSpace(it.Title) == "" {
		bad("no title")
	}
	if it.Year != 0 && (it.Year < 1800 || it.Year > l.Year+5) {
		bad("year %d out of range", it.Year)
	}
	if it.Season < 0 || (it.Season > 0 && it.Type != "show") {
		bad("season %d on a %s", it.Season, it.Type)
	}
	if it.SeasonTitle != "" && it.Season == 0 {
		bad("season_title without a season")
	}
	if it.Anime && it.Type != "show" && it.Type != "movie" {
		bad("anime on a %s", it.Type)
	}
	if it.Completion != "" && !completions[it.Completion] {
		bad("completion %q isn't beaten, 100%% or endless", it.Completion)
	}
	if it.Hours < 0 {
		bad("negative hours")
	}
	if it.SeriesIndex != 0 && it.Series == "" {
		bad("series_index without a series")
	}
	for _, u := range it.Links {
		if !strings.HasPrefix(u, "https://") && !strings.HasPrefix(u, "http://") {
			bad("link %q isn't a URL", u)
		}
	}
	if it.Ongoing && it.Status != "started" {
		bad("ongoing but status %q", it.Status)
	}
	for _, r := range it.Recommenders {
		if (r.Person == "") == (r.Text == "") {
			bad("a recommender needs a person or a text, not both")
		}
	}
	if it.Type == "board_game" && len(it.Plays) > 0 {
		if it.Status != "" {
			bad("a board game with plays has no status")
		}
	} else if !itemStatuses[it.Status] {
		bad("status %q isn't done, dropped, started or listed", it.Status)
	}
	if len(it.Plays) > 0 && it.Type != "board_game" {
		bad("plays on a %s", it.Type)
	}
	for k, p := range it.Plays {
		d, err := fuzzy.Parse(p.Date)
		switch {
		case err != nil:
			bad("play %d: %v", k+1, err)
		case d.Year() != l.Year:
			bad("play %d: date %s isn't in the log's year %d", k+1, p.Date, l.Year)
		case d.Precision() == fuzzy.Month:
			bad("play %d: date %s: use a day or the year", k+1, p.Date)
		}
		if !outcomes[p.Outcome] {
			bad("play %d: outcome %q isn't competitive, coop_win, coop_loss or unfinished", k+1, p.Outcome)
		}
		if p.Won != nil && p.Outcome != "competitive" {
			bad("play %d: won is for competitive plays", k+1)
		}
	}
	return probs
}
