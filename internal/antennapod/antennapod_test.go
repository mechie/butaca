package antennapod

import (
	"crypto/sha256"
	"os"
	"path/filepath"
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

func ms(t *testing.T, s string) int64 {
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

// writeBackup builds an AntennaPod-shaped database at path.
func writeBackup(t *testing.T, path string, feeds []fd) {
	t.Helper()
	d, err := driver.Open("file:" + path)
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

func TestShareable(t *testing.T) {
	for url, want := range map[string]bool{
		"https://feeds.example.com/harbor.rss":                             true,
		"http://feeds.example.com/harbor":                                  true,
		"https://feeds.example.com/the-long-and-winding-harbor-tales-show": true,
		"https://www.omnycontent.com/d/playlist/1f0e7d3a-52c4-4a18-9b6e-0d2f4c8a7e11/3a9c1b72-6e0d-4f25-8c41-7b5d2e9f0a36/podcast.rss": true,
		"https://feeds.acast.com/public/shows/64b7f1c2a9d3e80012f4c6ab":                                                                true,
		"https://feeds.megaphone.fm/ABCD1234567890":                                                                                    true,
		"https://feeds.megaphone.fm/WXYZ123456789012":                                                                                  true,
		"https://feeds.feedburner.com/TheLongAndWindingHarborTale":                                                                     true,
		"https://feeds.buzzsprout.com/1234567.rss":                                                                                     true,
		"https://www.buzzsprout.com/1234567.rss":                                                                                       true,
		"https://api.substack.com/feed/podcast/1234567.rss":                                                                            true,
		"https://feeds.libsyn.com/123456/rss":                                                                                          true,
		"https://harbor.libsyn.com/rss":                                                                                                true,
		"https://feeds.simplecast.com/a1B2c3D4":                                                                                        true,
		"https://anchor.fm/s/1a2b3c4d/podcast/rss":                                                                                     true,
		"https://feeds.soundcloud.com/users/soundcloud:users:123456789/sounds.rss":                                                     true,

		"https://members.example.com/rss?auth=abc":                                           false,
		"https://user:secret@feeds.example.com/feed.xml":                                     false,
		"antennapod_local:content://folder":                                                  false,
		"https://feeds.example.com/harbor.rss#token":                                         false,
		"https://members.example.com/harbor.rss":                                             false,
		"https://api.substack.com/feed/podcast/1234567/private/9f3Kq7ZxP2mL8vT1bN6cR4wY.rss": false,
		"https://feeds.example.com/private/harbor.rss":                                       false,
		"https://feeds.example.com/harbor-premium.rss":                                       false,
		"https://feeds.example.com/harbor;token=abc":                                         false,
		"https://feeds.example.com/1f0e7d3a-52c4-4a18-9b6e-0d2f4c8a7e11/rss":                 false,
		"https://feeds.example.com/episodes/64b7f1c2a9d3e80012f4c6ab.rss":                    false,
		"https://feeds.example.com/9f3Kq7ZxP2mL8vT1bN6c":                                     false,
		"https://feeds.example.com/QwErTyUiOpAsDfGhJkLzXcVbNmQwErTyUi":                       false,
		"https://feeds.example.com/for/someone@example.com/rss":                              false,
		"https://feeds.example.com/for/someone%40example.com/rss":                            false,
		"https://www.omnycontent.com/d/playlist/private/podcast.rss":                         false,
		"https://www.omnycontent.com/d/playlist/9f3Kq7ZxP2mL8vT1bN6c/podcast.rss":            false,
	} {
		if got := (Feed{URL: url}).Shareable(); got != want {
			t.Errorf("%s: %v", url, got)
		}
	}
}

func TestAssembleScrubsEmail(t *testing.T) {
	listened := []time.Time{time.Date(2025, 3, 1, 12, 0, 0, 0, time.UTC)}
	p := Assemble([]Feed{
		{URL: "https://example.com/a.rss", Title: "Harbor Tales (private feed for someone@example.com)", Listens: listened},
		{URL: "https://example.com/b.rss", Title: "someone@example.com", Listens: listened},
		{URL: "https://example.com/c.rss", Title: "Open Water", Listens: listened},
	}, time.UTC)
	want := map[string]bool{"Harbor Tales": true, "example.com": true, "Open Water": false}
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
	if _, err := Read(t.Context(), filepath.Join(dir, "missing.db")); err == nil {
		t.Error("read a missing file")
	}
}
