// Package antennapod reads an AntennaPod database export (Settings →
// Import/Export → Database export: a SQLite file) and works out which
// podcasts were listened to, and in which years. The format and its
// quirks are in docs/research/antennapod.md.
//
// The file is untrusted: it is opened read-only and immutable, only the
// columns below are read (never Feeds.username or Feeds.password), and
// odd values are skipped rather than trusted.
package antennapod

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/db"
	"github.com/mechie/butaca/internal/provider"
)

// Feed states (Feeds.state).
const (
	Subscribed    = 0
	NotSubscribed = 1 // previewed, or played without subscribing
	Archived      = 2
)

// An episode counts as listened to when at least this much of it was
// played, or at least half of it.
const minListen = time.Minute

// Feed is one podcast in the backup with what it says about listening.
type Feed struct {
	URL   string `json:"feed_url"` // Feeds.download_url: the feed's identity
	Title string `json:"title"`    // the user's custom title, else the feed's
	// TitleScrubbed: the title held an email or web address, now removed. It
	// can be a private feed's, so the match goes to review.
	TitleScrubbed bool `json:"title_scrubbed,omitempty"`
	// TitleHadURL: a web address was removed, not only an email. It told
	// the podcast from others titled alike, so what's left doesn't.
	TitleHadURL bool `json:"title_had_url,omitempty"`
	// TitleFromHost: the feed had no title (or only an address), so
	// the feed URL's host stands in. Other feeds on that host get the same
	// one, so it is no way to tell podcasts apart.
	TitleFromHost bool   `json:"title_from_host,omitempty"`
	Author        string `json:"author,omitempty"`
	Link          string `json:"link,omitempty"` // the podcast's website
	State         int    `json:"state"`
	Episodes      int    `json:"episodes"` // episodes the app knows of
	Played        int    `json:"played"`   // of them, marked played (by listening or by hand)
	// Newest is the newest episode's publication time; zero if none.
	Newest time.Time `json:"newest,omitzero"`
	// Listens are the dated listens: for each episode listened to, its
	// last-played time and its playback-history time (when set).
	Listens []time.Time `json:"-"`
}

// Web reports whether the feed is fetched over http(s). Local folders
// added as feeds (antennapod_local:...) aren't.
func (f Feed) Web() bool {
	u, err := url.Parse(f.URL)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != ""
}

// Read reads the feeds of an AntennaPod backup, never writing to it.
func Read(ctx context.Context, path string) ([]Feed, error) {
	d, err := db.OpenImmutable(ctx, path)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	cols := map[string]map[string]bool{}
	for _, t := range []string{"Feeds", "FeedItems", "FeedMedia"} {
		if cols[t], err = columns(ctx, d, t); err != nil {
			return nil, err
		}
	}
	for t, need := range map[string][]string{
		"Feeds":     {"id", "title", "download_url"},
		"FeedItems": {"id", "feed", "read", "pubDate"},
		"FeedMedia": {"feeditem", "duration", "played_duration", "last_played_time", "playback_completion_date"},
	} {
		for _, c := range need {
			if !cols[t][strings.ToLower(c)] {
				return nil, fmt.Errorf("not an AntennaPod backup (or an unknown version): %s has no %s column", t, c)
			}
		}
	}
	opt := func(table, col, expr, fallback string) string {
		if cols[table][col] {
			return expr
		}
		return fallback
	}
	// #nosec G202 -- only fixed SQL fragments are joined
	feeds, byID, err := readFeeds(ctx, d, `SELECT id, `+opt("Feeds", "custom_title", "coalesce(custom_title, '')", "''")+`, coalesce(title, ''),
			coalesce(download_url, ''), `+opt("Feeds", "author", "coalesce(author, '')", "''")+`,
			`+opt("Feeds", "link", "coalesce(link, '')", "''")+`, `+opt("Feeds", "state", integer("state", "0"), "0")+`
		FROM Feeds WHERE typeof(id) = 'integer' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	if err := countEpisodes(ctx, d, feeds, byID); err != nil {
		return nil, err
	}
	// #nosec G202 -- only fixed SQL fragments are joined
	rows, err := d.QueryContext(ctx, `SELECT feed, last, history FROM (
			SELECT i.feed, i.id, `+integer("m.last_played_time", "0")+` AS last, `+integer("m.playback_completion_date", "0")+` AS history,
				`+integer("m.played_duration", "0")+` AS played, `+integer("m.duration", "0")+` AS duration
			FROM FeedMedia m JOIN (SELECT id, min(feed) AS feed FROM FeedItems
				WHERE typeof(id) = 'integer' AND typeof(feed) = 'integer' GROUP BY id) i ON i.id = m.feeditem
			WHERE typeof(m.feeditem) = 'integer')
		WHERE (last > 0 OR history > 0) AND (played >= ? OR (duration > 0 AND 2 * played >= duration AND played > 0))
		ORDER BY feed, id`, minListen.Milliseconds())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var feed, last, history int64
		if err := rows.Scan(&feed, &last, &history); err != nil {
			return nil, err
		}
		i, ok := byID[feed]
		if !ok {
			continue // an episode of a removed feed
		}
		for _, ms := range []int64{last, history} {
			if t, ok := millis(ms); ok {
				feeds[i].Listens = append(feeds[i].Listens, t)
			}
		}
	}
	return feeds, rows.Err()
}

// readFeeds runs q, the feeds query Read builds, and indexes the feeds
// by their AntennaPod ID.
func readFeeds(ctx context.Context, d *sql.DB, q string) ([]Feed, map[int64]int, error) {
	rows, err := d.QueryContext(ctx, q)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var feeds []Feed
	byID := map[int64]int{}
	for rows.Next() {
		var f Feed
		var id int64
		var custom string
		if err := rows.Scan(&id, &custom, &f.Title, &f.URL, &f.Author, &f.Link, &f.State); err != nil {
			return nil, nil, err
		}
		if _, ok := byID[id]; ok {
			continue // a forged file can repeat an ID
		}
		if custom = clean(custom); custom != "" {
			f.Title = custom
		}
		f.Title, f.URL, f.Author, f.Link = clean(f.Title), valid(strings.TrimSpace(f.URL)), clean(f.Author), valid(strings.TrimSpace(f.Link))
		byID[id] = len(feeds)
		feeds = append(feeds, f)
	}
	return feeds, byID, rows.Err()
}

// countEpisodes counts each feed's episodes in one pass: FeedItems may
// have no index on feed.
func countEpisodes(ctx context.Context, d *sql.DB, feeds []Feed, byID map[int64]int) error {
	// #nosec G202 -- only fixed SQL fragments are joined
	rows, err := d.QueryContext(ctx, `SELECT feed, count(*), sum(read = 1), coalesce(max(iif(pub >= ? AND pub < ?, pub, NULL)), 0)
		FROM (SELECT feed, `+integer("read", "0")+` AS read, `+integer("pubDate", "0")+` AS pub FROM FeedItems WHERE typeof(feed) = 'integer')
		GROUP BY feed`, firstMilli, endMilli)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var feed, newest int64
		var episodes, played int
		if err := rows.Scan(&feed, &episodes, &played, &newest); err != nil {
			return err
		}
		if i, ok := byID[feed]; ok {
			feeds[i].Episodes, feeds[i].Played = episodes, played
			if t, ok := millis(newest); ok {
				feeds[i].Newest = t
			}
		}
	}
	return rows.Err()
}

// integer is col's value when it holds an integer, else def: SQLite keeps
// any value in any column, and AntennaPod writes only integers in these.
func integer(col, def string) string {
	return `iif(typeof(` + col + `) = 'integer', ` + col + `, ` + def + `)`
}

// columns lists a table's columns, in lower case. The name must be an
// ordinary table: a view (or a virtual table) can run any query, a
// recursive one without end, when it is read. Its type comes from
// sqlite_schema, which a table in the file can't shadow as one named
// pragma_table_list would. Generated columns, whose
// expressions run when read, are left out (table_info hides them), so a
// required one reads as missing.
func columns(ctx context.Context, d *sql.DB, table string) (map[string]bool, error) {
	var typ string
	err := d.QueryRowContext(ctx, `SELECT iif(type = 'table' AND sql LIKE 'CREATE VIRTUAL%', 'virtual table', type)
		FROM sqlite_schema WHERE type IN ('table', 'view') AND name = ? COLLATE NOCASE`, table).Scan(&typ)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("not an AntennaPod backup: no %s table", table)
	}
	if err != nil {
		return nil, fmt.Errorf("not an AntennaPod backup: %w", err)
	}
	if typ != "table" {
		return nil, fmt.Errorf("not an AntennaPod backup: %s is a %s, not a table", table, typ)
	}
	rows, err := d.QueryContext(ctx, `SELECT lower(name) FROM pragma_table_info(?)`, table)
	if err != nil {
		return nil, fmt.Errorf("not an AntennaPod backup: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		out[name] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("not an AntennaPod backup: no %s table", table)
	}
	return out, nil
}

// AntennaPod's Unix milliseconds are taken from 2000 to the end of 2998
// in UTC: a fuzzy date's year is 1000–2999, and the last hours of 2999
// are already 3000 east of UTC.
var (
	firstMilli = time.Date(2000, time.January, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
	endMilli   = time.Date(2999, time.January, 1, 0, 0, 0, 0, time.UTC).UnixMilli()
)

// millis converts AntennaPod's Unix milliseconds, refusing zero and
// anything outside firstMilli to endMilli.
func millis(ms int64) (time.Time, bool) {
	return time.UnixMilli(ms).UTC(), ms >= firstMilli && ms < endMilli
}

// clean collapses runs of white space (feed titles carry newlines).
func clean(s string) string { return strings.Join(strings.Fields(valid(s)), " ") }

// valid replaces what isn't UTF-8: a text column can hold a blob of any
// bytes.
func valid(s string) string { return strings.ToValidUTF8(s, "\uFFFD") }

// How long without a new episode a feed counts as ended, and how recent
// a listen keeps a podcast in progress, both measured back from the
// backup's own time (Plan.AsOf).
const (
	endedAfter    = 90 * 24 * time.Hour
	currentWithin = 183 * 24 * time.Hour
)

// Pass statuses a podcast can get (the passes table's).
const (
	StatusDone       = "done"
	StatusInProgress = "in_progress"
	StatusPaused     = "paused"
)

// Podcast is what the import makes of a feed with dated listens: one
// pass, and the years it was listened in.
type Podcast struct {
	Feed
	Status   string `json:"status"`
	Ongoing  bool   `json:"ongoing,omitempty"`
	Started  string `json:"started"`            // first dated listen, YYYY-MM-DD
	Finished string `json:"finished,omitempty"` // last one, when done
	Last     string `json:"last"`               // last dated listen
	Years    []int  `json:"years"`
}

// Plan is what the import would write.
type Plan struct {
	// AsOf is the backup's own time: the newest timestamp it holds (a
	// listen, or an episode's publication). "Recent" and "ended" are
	// measured from it, not from today, so an old backup reads the same
	// whenever it is imported.
	AsOf     time.Time `json:"as_of"`
	Podcasts []Podcast `json:"podcasts"`
	Unheard  []Feed    `json:"unheard,omitempty"` // web feeds with no dated listen: skipped
	NotWeb   []Feed    `json:"not_web,omitempty"` // local folders: skipped
}

// Assemble turns feeds into a plan. Dates and years are taken in loc.
//
//   - A podcast is done when every episode is marked played and no new
//     episode came out in the 90 days before the backup, whatever the
//     feed's state. It finished on its last listen.
//   - Otherwise it is in progress (ongoing: still releasing, so its years
//     come only from its listens) when still subscribed and listened to
//     in the half year before the backup; else paused.
//   - Its years are the years of its dated listens.
func Assemble(feeds []Feed, loc *time.Location) Plan {
	var p Plan
	for _, f := range feeds {
		for _, t := range f.Listens {
			if t.After(p.AsOf) {
				p.AsOf = t
			}
		}
		if f.Newest.After(p.AsOf) {
			p.AsOf = f.Newest
		}
	}
	for _, f := range feeds {
		title := f.Title
		f.Title, f.TitleScrubbed = provider.ScrubTitle(title, f.URL)
		lessEmail, _ := provider.ScrubEmail(title)
		f.TitleHadURL = f.Title != lessEmail
		switch {
		case !f.Web():
			p.NotWeb = append(p.NotWeb, f)
			continue
		case len(f.Listens) == 0:
			p.Unheard = append(p.Unheard, f)
			continue
		}
		if f.Title == "" {
			u, _ := url.Parse(f.URL)
			f.Title, f.TitleFromHost = u.Host, true
		}
		first, last := slices.MinFunc(f.Listens, time.Time.Compare), slices.MaxFunc(f.Listens, time.Time.Compare)
		pc := Podcast{Feed: f, Started: day(first, loc), Last: day(last, loc)}
		for _, t := range f.Listens {
			if y := t.In(loc).Year(); !slices.Contains(pc.Years, y) {
				pc.Years = append(pc.Years, y)
			}
		}
		slices.Sort(pc.Years)
		ended := !f.Newest.IsZero() && p.AsOf.Sub(f.Newest) > endedAfter
		switch {
		case f.Episodes > 0 && f.Played == f.Episodes && ended:
			pc.Status, pc.Finished = StatusDone, pc.Last
		case f.State == Subscribed && p.AsOf.Sub(last) <= currentWithin:
			pc.Status, pc.Ongoing = StatusInProgress, true
		default:
			pc.Status = StatusPaused
		}
		p.Podcasts = append(p.Podcasts, pc)
	}
	byTitle := func(a, b Feed) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Title), strings.ToLower(b.Title)), cmp.Compare(a.URL, b.URL))
	}
	slices.SortFunc(p.Podcasts, func(a, b Podcast) int { return byTitle(a.Feed, b.Feed) })
	slices.SortFunc(p.Unheard, byTitle)
	return p
}

func day(t time.Time, loc *time.Location) string { return t.In(loc).Format(time.DateOnly) }
