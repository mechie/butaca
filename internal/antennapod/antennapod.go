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
	// TitleScrubbed: the title held an email address, now removed. It came
	// from a private feed, so the match goes to review.
	TitleScrubbed bool   `json:"title_scrubbed,omitempty"`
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
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Host != ""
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
			if !cols[t][c] {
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
	q := `SELECT f.id, coalesce(` + opt("Feeds", "custom_title", "nullif(trim(f.custom_title), ''), ", "") + `f.title, ''),
			coalesce(f.download_url, ''), ` + opt("Feeds", "author", "coalesce(f.author, '')", "''") + `,
			` + opt("Feeds", "link", "coalesce(f.link, '')", "''") + `, ` + opt("Feeds", "state", "coalesce(f.state, 0)", "0") + `,
			(SELECT count(*) FROM FeedItems i WHERE i.feed = f.id),
			(SELECT count(*) FROM FeedItems i WHERE i.feed = f.id AND i.read = 1),
			(SELECT coalesce(max(i.pubDate), 0) FROM FeedItems i WHERE i.feed = f.id)
		FROM Feeds f ORDER BY f.id`
	feeds, byID, err := readFeeds(ctx, d, q)
	if err != nil {
		return nil, err
	}
	rows, err := d.QueryContext(ctx, `SELECT i.feed, coalesce(m.last_played_time, 0), coalesce(m.playback_completion_date, 0)
		FROM FeedMedia m JOIN FeedItems i ON i.id = m.feeditem
		WHERE (m.last_played_time > 0 OR m.playback_completion_date > 0)
			AND (m.played_duration >= ? OR (m.duration > 0 AND 2 * m.played_duration >= m.duration AND m.played_duration > 0))
		ORDER BY i.feed, i.id`, minListen.Milliseconds())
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
		var id, newest int64
		if err := rows.Scan(&id, &f.Title, &f.URL, &f.Author, &f.Link, &f.State, &f.Episodes, &f.Played, &newest); err != nil {
			return nil, nil, err
		}
		f.Title, f.URL, f.Author, f.Link = clean(f.Title), strings.TrimSpace(f.URL), clean(f.Author), strings.TrimSpace(f.Link)
		if t, ok := millis(newest); ok {
			f.Newest = t
		}
		byID[id] = len(feeds)
		feeds = append(feeds, f)
	}
	return feeds, byID, rows.Err()
}

func columns(ctx context.Context, d *sql.DB, table string) (map[string]bool, error) {
	rows, err := d.QueryContext(ctx, `PRAGMA table_info(`+table+`)`)
	if err != nil {
		return nil, fmt.Errorf("not an AntennaPod backup: %w", err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var cid, notNull, pk int
		var name, typ string
		var dflt any
		if err := rows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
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

// millis converts AntennaPod's Unix milliseconds, refusing zero and
// anything outside 2000–2999 (a fuzzy date needs a four-digit year).
func millis(ms int64) (time.Time, bool) {
	t := time.UnixMilli(ms).UTC()
	return t, ms > 0 && t.Year() >= 2000 && t.Year() <= 2999
}

// clean collapses runs of white space (feed titles carry newlines).
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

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
		f.Title, f.TitleScrubbed = provider.ScrubEmail(f.Title)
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
			f.Title = u.Host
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
