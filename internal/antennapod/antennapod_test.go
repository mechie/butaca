package antennapod

import (
	"context"
	"crypto/sha256"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	_ "time/tzdata"

	"github.com/ncruces/go-sqlite3/driver"
)

// The tables of an AntennaPod backup, cut down to the columns that matter
// (and the two that must never be read).
const schema = `
CREATE TABLE Feeds (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT, custom_title TEXT, download_url TEXT,
	link TEXT, author TEXT, username TEXT, password TEXT, state INTEGER DEFAULT 0);
CREATE TABLE FeedItems (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT, pubDate INTEGER, read INTEGER,
	media INTEGER, feed INTEGER);
CREATE TABLE FeedMedia (id INTEGER PRIMARY KEY AUTOINCREMENT, duration INTEGER, position INTEGER,
	playback_completion_date INTEGER, feeditem INTEGER, played_duration INTEGER, last_played_time INTEGER);
`

type ep struct {
	pub      string // RFC 3339
	read     int    // -1 new, 0 unplayed, 1 played
	duration time.Duration
	played   time.Duration
	last     string // last played (RFC 3339), "" = never
	history  string // playback history, "" = none
}

type fd struct {
	title, custom, url string
	state              int
	eps                []ep
}

func ms(t testing.TB, s string) int64 {
	t.Helper()
	if s == "" {
		return 0
	}
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v.UnixMilli()
}

// fileURL is path as a SQLite URI: test folders are named after their
// test, and a fuzz seed's ("seed#0") holds a "#".
func fileURL(path string) string {
	return (&url.URL{Scheme: "file", OmitHost: true, Path: path}).String()
}

// writeBackup builds an AntennaPod-shaped database at path.
func writeBackup(t testing.TB, path string, feeds []fd) {
	t.Helper()
	d, err := driver.Open(fileURL(path))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(schema); err != nil {
		t.Fatal(err)
	}
	for _, f := range feeds {
		res, err := d.Exec(`INSERT INTO Feeds (title, custom_title, download_url, link, author, username, password, state)
			VALUES (?, nullif(?, ''), ?, 'https://example.com/show', 'Example Audio', 'user', 'hunter2', ?)`, f.title, f.custom, f.url, f.state)
		if err != nil {
			t.Fatal(err)
		}
		feedID, _ := res.LastInsertId()
		for i, e := range f.eps {
			res, err := d.Exec(`INSERT INTO FeedItems (title, pubDate, read, feed) VALUES (?, ?, ?, ?)`,
				"Episode "+string(rune('A'+i)), ms(t, e.pub), e.read, feedID)
			if err != nil {
				t.Fatal(err)
			}
			item, _ := res.LastInsertId()
			if _, err := d.Exec(`INSERT INTO FeedMedia (duration, position, playback_completion_date, feeditem, played_duration, last_played_time)
				VALUES (?, 0, ?, ?, ?, ?)`, e.duration.Milliseconds(), ms(t, e.history), item, e.played.Milliseconds(), ms(t, e.last)); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// exampleFeeds: invented podcasts covering each rule. The backup's
// newest timestamp is 2026-10-01 (an episode), so "ended" means nothing
// new since 2026-07-03 and "recent" means heard after 2026-03-31.
func exampleFeeds() []fd {
	hour := time.Hour
	return []fd{
		// Still going, heard recently. Its first listen is New Year's Eve
		// in UTC, already 2025 in Madrid.
		{title: "Harbor Talk", url: "https://feeds.example.com/harbor.rss", eps: []ep{
			{pub: "2024-12-20T08:00:00Z", read: 1, duration: hour, played: hour, last: "2024-12-31T23:30:00Z", history: "2024-12-31T23:30:05Z"},
			{pub: "2026-09-28T08:00:00Z", read: 1, duration: hour, played: hour, last: "2026-09-30T19:00:00Z", history: "2026-09-30T19:00:01Z"},
			{pub: "2026-09-29T08:00:00Z", read: 0, duration: hour},
		}},
		// Every episode played and nothing new for over a year: done.
		{title: "The Lighthouse Case", url: "https://feeds.example.com/lighthouse.rss", eps: []ep{
			{pub: "2023-01-10T08:00:00Z", read: 1, duration: hour, played: hour, last: "2024-02-01T10:00:00Z", history: "2024-02-01T10:00:00Z"},
			{pub: "2023-01-17T08:00:00Z", read: 1, duration: hour, played: hour, last: "2024-03-05T10:00:00Z", history: "2024-03-05T10:00:00Z"},
			// Marked played by hand: no date, but it counts as played.
			{pub: "2023-01-24T08:00:00Z", read: 1, duration: hour},
		}},
		// Heard a while ago, not finished: paused. The 40-second episode
		// of a minute counts (over half of it), the 30 seconds of an hour
		// don't.
		{title: "Old Wires", custom: "Old Wires (archive)", url: "https://feeds.example.com/wires.rss", eps: []ep{
			{pub: "2024-06-01T08:00:00Z", read: 1, duration: time.Minute, played: 40 * time.Second, last: "2025-01-15T10:00:00Z", history: "2025-01-15T10:00:00Z"},
			{pub: "2024-06-08T08:00:00Z", read: 0, duration: hour, played: 30 * time.Second, last: "2026-08-01T10:00:00Z"},
			{pub: "2026-08-01T08:00:00Z", read: -1, duration: hour},
		}},
		// Every episode played, nothing new for over 90 days: done,
		// archived or not.
		{title: "Short Run", url: "https://feeds.example.com/short-run.rss", state: Archived, eps: []ep{
			{pub: "2026-05-01T08:00:00Z", read: 1, duration: hour, played: hour, last: "2026-05-02T10:00:00Z"},
		}},
		// Played without subscribing, recently: paused.
		{title: "Guest Spot", url: "https://feeds.example.com/guest.rss", state: NotSubscribed, eps: []ep{
			{pub: "2026-09-01T08:00:00Z", read: 1, duration: hour, played: hour, last: "2026-09-02T10:00:00Z"},
		}},
		// A private feed: its URL carries a token.
		{title: "Members Hour", url: "https://members.example.com/rss/members?auth=abc123", eps: []ep{
			{pub: "2026-09-01T08:00:00Z", read: 1, duration: hour, played: hour, last: "2026-09-10T10:00:00Z"},
		}},
		// Every episode played, but one came out in the last 90 days:
		// not done yet.
		{title: "Recent Run", url: "https://feeds.example.com/recent-run.rss", eps: []ep{
			{pub: "2026-08-15T08:00:00Z", read: 1, duration: hour, played: hour, last: "2026-08-16T10:00:00Z"},
		}},
		// Subscribed, all marked played by hand, never heard: skipped. Its
		// episode is the backup's newest timestamp.
		{title: "Quiet Feed", url: "https://feeds.example.com/quiet.rss", eps: []ep{
			{pub: "2026-10-01T08:00:00Z", read: 1, duration: hour},
		}},
		// A local folder: skipped.
		{title: "Phone recordings", url: "antennapod_local:content://folder", eps: []ep{
			{pub: "2026-01-01T08:00:00Z", read: 1, duration: hour, played: hour, last: "2026-01-02T10:00:00Z"},
		}},
	}
}

func TestReadAndAssemble(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AntennaPodBackup.db")
	writeBackup(t, path, exampleFeeds())
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	feeds, err := Read(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	// Read only: the file is unchanged and nothing appeared next to it.
	after, _ := os.ReadFile(path)
	if sha256.Sum256(before) != sha256.Sum256(after) {
		t.Error("reading changed the backup")
	}
	if files, _ := os.ReadDir(filepath.Dir(path)); len(files) != 1 {
		t.Errorf("files next to the backup: %v", files)
	}
	if len(feeds) != 9 || feeds[2].Title != "Old Wires (archive)" || feeds[0].Episodes != 3 || feeds[0].Played != 2 {
		t.Fatalf("feeds %+v", feeds)
	}

	madrid, err := time.LoadLocation("Europe/Madrid")
	if err != nil {
		t.Fatal(err)
	}
	p := Assemble(feeds, madrid)
	if got := p.AsOf.Format(time.RFC3339); got != "2026-10-01T08:00:00Z" {
		t.Errorf("as of %s", got)
	}
	type want struct {
		status            string
		ongoing           bool
		started, finished string
		years             []int
	}
	wants := map[string]want{
		"Harbor Talk":         {StatusInProgress, true, "2025-01-01", "", []int{2025, 2026}},
		"The Lighthouse Case": {StatusDone, false, "2024-02-01", "2024-03-05", []int{2024}},
		"Old Wires (archive)": {StatusPaused, false, "2025-01-15", "", []int{2025}},
		"Short Run":           {StatusDone, false, "2026-05-02", "2026-05-02", []int{2026}},
		"Recent Run":          {StatusInProgress, true, "2026-08-16", "", []int{2026}},
		"Guest Spot":          {StatusPaused, false, "2026-09-02", "", []int{2026}},
		"Members Hour":        {StatusInProgress, true, "2026-09-10", "", []int{2026}},
	}
	var names []string
	for _, pc := range p.Podcasts {
		names = append(names, pc.Title)
		w, ok := wants[pc.Title]
		if !ok {
			t.Errorf("unexpected %q", pc.Title)
			continue
		}
		if pc.Status != w.status || pc.Ongoing != w.ongoing || pc.Started != w.started || pc.Finished != w.finished || !slices.Equal(pc.Years, w.years) {
			t.Errorf("%s: %+v", pc.Title, pc)
		}
	}
	if !slices.IsSortedFunc(names, func(a, b string) int { return strings.Compare(strings.ToLower(a), strings.ToLower(b)) }) {
		t.Errorf("order %v", names)
	}
	if len(p.Unheard) != 1 || p.Unheard[0].Title != "Quiet Feed" || len(p.NotWeb) != 1 {
		t.Errorf("unheard %+v, not web %+v", p.Unheard, p.NotWeb)
	}

	// Years and dates follow the time zone.
	for _, pc := range Assemble(feeds, time.UTC).Podcasts {
		if pc.Title == "Harbor Talk" && (pc.Started != "2024-12-31" || !slices.Equal(pc.Years, []int{2024, 2026})) {
			t.Errorf("in UTC: %+v", pc)
		}
	}
}

func TestAssembleScrubsTitles(t *testing.T) {
	listened := []time.Time{time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)}
	p := Assemble([]Feed{
		{URL: "https://example.com/a.rss", Title: "Harbor Tales (private feed for someone@example.com)", Listens: listened},
		{URL: "https://example.com/b.rss", Title: "someone@example.com", Listens: listened},
		{URL: "https://example.com/c.rss", Title: "Open Water", Listens: listened},
		// Taken out as a feed's address, before what looks like an email in
		// it is and leaves the rest.
		{URL: "https://example.com:8443/rss/a-token", Title: "Small Hours sam:secret@example.com:8443/rss/a-token", Listens: listened},
	}, time.UTC)
	want := map[string]bool{"Harbor Tales": true, "example.com": true, "Open Water": false, "Small Hours": true}
	if len(p.Podcasts) != len(want) {
		t.Fatalf("%+v", p.Podcasts)
	}
	for _, pc := range p.Podcasts {
		if scrubbed, ok := want[pc.Title]; !ok || scrubbed != pc.TitleScrubbed {
			t.Errorf("%q: scrubbed %v", pc.Title, pc.TitleScrubbed)
		}
	}
}

func TestNotABackup(t *testing.T) {
	dir := t.TempDir()
	junk := filepath.Join(dir, "notes.txt")
	os.WriteFile(junk, []byte("not a database at all, just some text that is long enough"), 0o600)
	if _, err := Read(t.Context(), junk); err == nil {
		t.Error("read a text file")
	}
	other := filepath.Join(dir, "other.db")
	d, err := driver.Open("file:" + other)
	if err != nil {
		t.Fatal(err)
	}
	d.Exec(`CREATE TABLE Feeds (id INTEGER PRIMARY KEY, name TEXT)`)
	d.Close()
	if _, err := Read(t.Context(), other); err == nil || !strings.Contains(err.Error(), "AntennaPod") {
		t.Errorf("another database: %v", err)
	}
	// A view where a table should be is refused before it is read: a
	// recursive one would never end.
	view := filepath.Join(dir, "view.db")
	d, err = driver.Open(fileURL(view))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(schema + `ALTER TABLE Feeds RENAME TO RealFeeds;
		CREATE VIEW Feeds AS WITH RECURSIVE r(id) AS (SELECT 1 UNION ALL SELECT id + 1 FROM r)
			SELECT id, 't' AS title, 'https://feeds.example.com/' || id AS download_url FROM r`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := Read(ctx, view); err == nil || !strings.Contains(err.Error(), "Feeds is a view") {
		t.Errorf("a view as Feeds: %v", err)
	}
	// Nor can a table named for the pragma that lists tables vouch for it.
	d, err = driver.Open(fileURL(view))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`CREATE TABLE pragma_table_list (schema, name, type, ncol, wr, strict);
		INSERT INTO pragma_table_list VALUES ('main', 'Feeds', 'table', 3, 0, 0), ('main', 'FeedItems', 'table', 4, 0, 0),
			('main', 'FeedMedia', 'table', 5, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	d.Close()
	if _, err := Read(ctx, view); err == nil || !strings.Contains(err.Error(), "Feeds is a view") {
		t.Errorf("a view as Feeds, with a forged table list: %v", err)
	}
	if _, err := Read(t.Context(), filepath.Join(dir, "missing.db")); err == nil {
		t.Error("read a missing file")
	}
}

func TestMillis(t *testing.T) {
	for _, c := range []struct {
		name string
		ms   int64
		ok   bool
	}{
		{"zero", 0, false},
		{"one", 1, false},
		{"negative", -1, false},
		{"before 2000", time.Date(1999, 12, 31, 23, 59, 59, 999e6, time.UTC).UnixMilli(), false},
		{"start of 2000", time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), true},
		{"end of 2998", time.Date(2998, 12, 31, 23, 59, 59, 999e6, time.UTC).UnixMilli(), true},
		// Already 3000 east of UTC, which no fuzzy date holds.
		{"start of 2999", time.Date(2999, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), false},
		{"end of 2999", time.Date(2999, 12, 31, 23, 0, 0, 0, time.UTC).UnixMilli(), false},
		{"start of 3000", time.Date(3000, 1, 1, 0, 0, 0, 0, time.UTC).UnixMilli(), false},
		{"recent", time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC).UnixMilli(), true},
	} {
		got, ok := millis(c.ms)
		if ok != c.ok || got.UnixMilli() != c.ms || got.Location() != time.UTC {
			t.Errorf("%s: millis(%d) = %v, %v", c.name, c.ms, got, ok)
		}
	}
}

func TestFeedWeb(t *testing.T) {
	for url, want := range map[string]bool{
		"https://example.com/feed.rss": true,
		"http://example.com/feed.rss":  true,
		"HTTPS://example.com/feed.rss": true,
		"https://":                     false,
		"http://":                      false,
		"https:///feed.rss":            false,
		"http://:":                     false, // a host (":"), but no hostname
		"http://:8443":                 false,
		"ftp://example.com/feed.rss":   false,
		"antennapod_local:content://x": false,
		"example.com/feed.rss":         false,
		"":                             false,
		"%zz":                          false,
	} {
		if got := (Feed{URL: url}).Web(); got != want {
			t.Errorf("Feed{%q}.Web() = %v", url, got)
		}
	}
}

func TestAssembleThresholds(t *testing.T) {
	asOf := time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)
	feed := func(name string, episodes, played int, newest, last time.Time, state int) Feed {
		return Feed{
			URL: "https://example.com/" + name, Title: name, State: state,
			Episodes: episodes, Played: played, Newest: newest, Listens: []time.Time{last},
		}
	}
	anchor := feed("anchor", 1, 0, asOf, asOf, NotSubscribed)
	for _, c := range []struct {
		feed Feed
		want string
	}{
		{feed("ended-exactly-90-days", 2, 2, asOf.Add(-endedAfter), asOf.Add(-endedAfter), NotSubscribed), StatusPaused},
		{feed("ended-past-90-days", 2, 2, asOf.Add(-endedAfter-time.Second), asOf.Add(-endedAfter-time.Second), NotSubscribed), StatusDone},
		{feed("no-episodes", 0, 0, asOf.Add(-endedAfter-time.Hour), asOf.Add(-endedAfter-time.Hour), NotSubscribed), StatusPaused},
		{feed("one-unplayed", 2, 1, asOf.Add(-endedAfter-time.Hour), asOf.Add(-endedAfter-time.Hour), NotSubscribed), StatusPaused},
		{feed("no-newest", 2, 2, time.Time{}, asOf.Add(-endedAfter-time.Hour), NotSubscribed), StatusPaused},
		{feed("subscribed-exactly-183-days", 2, 1, asOf, asOf.Add(-currentWithin), Subscribed), StatusInProgress},
		{feed("subscribed-past-183-days", 2, 1, asOf, asOf.Add(-currentWithin-time.Second), Subscribed), StatusPaused},
		{feed("unsubscribed-recent", 2, 1, asOf, asOf, NotSubscribed), StatusPaused},
	} {
		p := Assemble([]Feed{anchor, c.feed}, time.UTC)
		var got string
		for _, pc := range p.Podcasts {
			if pc.Title == c.feed.Title {
				got = pc.Status
			}
		}
		if got != c.want {
			t.Errorf("%s: %q, want %q", c.feed.Title, got, c.want)
		}
	}
}

// openSQL writes a database at path from SQL.
func openSQL(t *testing.T, path, q string) {
	t.Helper()
	d, err := driver.Open(fileURL(path))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if _, err := d.Exec(q); err != nil {
		t.Fatal(err)
	}
}

// A backup is untrusted, and SQLite keeps any value in any column. What
// AntennaPod never writes reads as absent: a number column holding
// anything but an integer, a feed whose ID isn't an integer or repeats
// one. Names match in any case, as SQLite's do.
func TestOddBackups(t *testing.T) {
	const tables = `
		CREATE TABLE FEEDS (ID, Title, Custom_Title, DOWNLOAD_URL, State);
		CREATE TABLE feeditems (id, feed, read, pubdate);
		CREATE TABLE FeedMedia (feeditem, duration, played_duration, last_played_time, playback_completion_date);`
	jan := func(day, hour int) time.Time { return time.Date(2025, time.January, day, hour, 0, 0, 0, time.UTC) }
	for _, c := range []struct {
		name, rows string
		want       []Feed
	}{
		{"text and blobs as numbers", `
			INSERT INTO Feeds VALUES (1, 'Odd Feed', x'4f6464ff', 'https://feeds.example.com/odd.rss', 'archived');
			INSERT INTO FeedItems VALUES (1, 1, 1, 1735718400000), (2, 1, '1', 1736323200000), (3, 1, 1, '1736928000000');
			INSERT INTO FeedMedia VALUES (1, 3600000, 3600000, 1735812000000, 0), (2, 3600000, 'all of it', 1736416800000, 0),
				(3, '3600000', 3600000, 'yesterday', x'00ff')`,
			[]Feed{{URL: "https://feeds.example.com/odd.rss", Title: "Odd\uFFFD", State: Subscribed, Episodes: 3, Played: 2,
				Newest: jan(8, 8), Listens: []time.Time{jan(2, 10)}}},
		},
		{"IDs that aren't integers", `
			INSERT INTO Feeds VALUES (1, 'Kept', char(9, 10, 160), 'https://feeds.example.com/kept', 0),
				(1, 'Same ID', NULL, 'https://feeds.example.com/same', 0), ('2', 'Text ID', NULL, 'https://feeds.example.com/text', 0),
				(3.0, 'Real ID', NULL, 'https://feeds.example.com/real', 0), (NULL, 'No ID', NULL, 'https://feeds.example.com/none', 0);
			INSERT INTO FeedItems VALUES (1, 1, 1, 1735718400000), (2, '1', 1, 1735718400000), ('3', 1, 1, 1735718400000);
			INSERT INTO FeedMedia VALUES (1, 3600000, 3600000, 1735722000000, 0), ('1', 3600000, 3600000, 1735725600000, 0),
				(3, 3600000, 3600000, 1735725600000, 0)`,
			[]Feed{{URL: "https://feeds.example.com/kept", Title: "Kept", Episodes: 2, Played: 2,
				Newest: jan(1, 8), Listens: []time.Time{jan(1, 9)}}},
		},
		{"an episode ID held twice", `
			INSERT INTO Feeds VALUES (1, 'Twice', NULL, 'https://feeds.example.com/twice', 0);
			INSERT INTO FeedItems VALUES (1, 1, 1, 1735718400000), (1, 1, 1, 1735718400000), (1, 1, 1, 1735718400000);
			INSERT INTO FeedMedia VALUES (1, 3600000, 3600000, 1735722000000, 0), (1, 3600000, 3600000, 1735725600000, 0)`,
			[]Feed{{URL: "https://feeds.example.com/twice", Title: "Twice", Episodes: 3, Played: 3,
				Newest: jan(1, 8), Listens: []time.Time{jan(1, 9), jan(1, 10)}}},
		},
		{"a publication date out of range", `
			INSERT INTO Feeds VALUES (1, 'Later', NULL, 'https://feeds.example.com/later', 0);
			INSERT INTO FeedItems VALUES (1, 1, 0, 1735718400000), (2, 1, 0, 32503680000000)`,
			[]Feed{{URL: "https://feeds.example.com/later", Title: "Later", Episodes: 2, Newest: jan(1, 8)}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "AntennaPodBackup.db")
			openSQL(t, path, tables+c.rows)
			feeds, err := Read(t.Context(), path)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(feeds, c.want) {
				t.Errorf("read\n%+v\nnot\n%+v", feeds, c.want)
			}
		})
	}
}

// Thousands of feeds and their episodes, in tables with no index and
// differing column types, are read in moments: each feed's episodes are
// counted in one pass, and episodes join their media through an index
// SQLite builds on the way.
func TestUnindexed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "AntennaPodBackup.db")
	openSQL(t, path, `
		CREATE TABLE Feeds (id, title TEXT, download_url TEXT);
		CREATE TABLE FeedItems (id, feed, read INTEGER, pubDate INTEGER);
		CREATE TABLE FeedMedia (feeditem INTEGER, duration INTEGER, played_duration INTEGER,
			last_played_time INTEGER, playback_completion_date INTEGER);
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4000)
		INSERT INTO Feeds SELECT i, 'Feed ' || i, 'https://feeds.example.com/' || i FROM n;
		WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 20000)
		INSERT INTO FeedItems SELECT i, i % 4000 + 1, 1, 1735725600000 FROM n;
		INSERT INTO FeedMedia SELECT id, 3600000, 3600000, 1735729200000, 0 FROM FeedItems`)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	feeds, err := Read(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if len(feeds) != 4000 || feeds[0].Title != "Feed 1" || feeds[0].Episodes != 5 || feeds[0].Played != 5 {
		t.Fatalf("%d feeds, the first %+v", len(feeds), feeds[0])
	}
	heard := 0
	for _, f := range feeds {
		heard += len(f.Listens)
	}
	if heard != 20000 {
		t.Errorf("%d listens", heard)
	}
}
