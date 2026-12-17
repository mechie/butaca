package antennapod

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/ncruces/go-sqlite3/driver"
)

// values reads SQL values out of fuzz input, so that a fuzzer drives what
// a backup's columns hold: SQLite keeps any type in any column, and a
// backup is untrusted.
type values struct{ b []byte }

func (v *values) byte() byte {
	if len(v.b) == 0 {
		return 0
	}
	c := v.b[0]
	v.b = v.b[1:]
	return c
}

func (v *values) int() int64 {
	var buf [8]byte
	n := copy(buf[:], v.b)
	v.b = v.b[n:]
	return int64(binary.LittleEndian.Uint64(buf[:]))
}

func (v *values) text() string {
	n := min(int(v.byte()), len(v.b))
	s := string(v.b[:n])
	v.b = v.b[n:]
	return s
}

// value is NULL, an integer (small, a time, or any), a real, text or a
// blob.
func (v *values) value() any {
	switch v.byte() % 8 {
	case 0:
		return nil
	case 1:
		return int64(v.byte()) - 2 // -2 to 253: states, read flags
	case 2:
		return time.Date(2000+int(v.byte()), time.January, 1, 0, 0, 0, 0, time.UTC).UnixMilli() + v.int()%(400*24*3600*1000)
	case 3:
		return v.int()
	case 4:
		return math.Float64frombits(uint64(v.int()))
	case 5:
		return v.text()
	case 6:
		return []byte(v.text())
	default:
		return int64(v.byte()) * 60_000 // minutes, as durations
	}
}

// fuzzBackup writes a backup with AntennaPod's tables (some optional
// columns left out, by the input's first byte) and rows of whatever the
// input holds.
func fuzzBackup(t testing.TB, path string, in []byte) {
	t.Helper()
	d, err := driver.Open(fileURL(path))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	v := &values{in}
	shape := v.byte()
	// The shape's other bits: Feeds.id untyped and set from the input
	// (any value, repeats included); the episodes' number columns without
	// a declared type (no affinity: numeric text stays text) or declared
	// TEXT; indexes on the references.
	idCol, num := "id INTEGER PRIMARY KEY AUTOINCREMENT", "INTEGER"
	if shape&(1<<4) != 0 {
		idCol = "id"
	}
	switch {
	case shape&(1<<5) != 0:
		num = ""
	case shape&(1<<7) != 0:
		num = "TEXT"
	}
	feedCols := []string{idCol, "title TEXT", "download_url TEXT"}
	opt := []string{"custom_title TEXT", "author TEXT", "link TEXT", "state " + num + " DEFAULT 0"}
	for i, c := range opt {
		if shape&(1<<i) == 0 {
			feedCols = append(feedCols, c)
		}
	}
	schema := `CREATE TABLE Feeds (` + strings.Join(feedCols, ", ") + `, username TEXT, password TEXT);
		CREATE TABLE FeedItems (id INTEGER PRIMARY KEY AUTOINCREMENT, title TEXT, pubDate N, read N, media N, feed N);
		CREATE TABLE FeedMedia (id INTEGER PRIMARY KEY AUTOINCREMENT, duration N, position N,
			playback_completion_date N, feeditem N, played_duration N, last_played_time N)`
	if shape&(1<<6) != 0 {
		schema += `; CREATE INDEX i_feed ON FeedItems (feed); CREATE INDEX m_item ON FeedMedia (feeditem)`
	}
	if _, err := d.Exec(strings.ReplaceAll(schema, " N", " "+num)); err != nil {
		t.Fatal(err)
	}
	var names []string
	if idCol == "id" {
		names = append(names, "id")
	}
	for _, c := range feedCols[1:] {
		names = append(names, strings.Fields(c)[0])
	}
	marks := strings.Repeat("?, ", len(names)) + "'user', 'secret'"
	for range v.byte() % 4 {
		args := make([]any, len(names))
		for i := range args {
			args[i] = v.value()
		}
		res, err := d.Exec(`INSERT INTO Feeds (`+strings.Join(names, ", ")+`, username, password) VALUES (`+marks+`)`, args...)
		if err != nil {
			t.Fatal(err)
		}
		var feed any
		if idCol == "id" {
			feed = args[0]
		} else {
			feed, _ = res.LastInsertId()
		}
		for range v.byte() % 4 {
			var feedRef any = feed
			if v.byte()%8 == 0 {
				feedRef = v.value() // an episode of a missing feed, or an odd reference
			}
			res, err := d.Exec(`INSERT INTO FeedItems (title, pubDate, read, feed) VALUES ('Episode', ?, ?, ?)`,
				v.value(), v.value(), feedRef)
			if err != nil {
				t.Fatal(err)
			}
			item, _ := res.LastInsertId()
			if _, err := d.Exec(`INSERT INTO FeedMedia (duration, position, playback_completion_date, feeditem, played_duration, last_played_time)
				VALUES (?, 0, ?, ?, ?, ?)`, v.value(), v.value(), item, v.value(), v.value()); err != nil {
				t.Fatal(err)
			}
		}
	}
}

// Whatever a backup's rows hold, Read reads it without failing, and
// Assemble makes a plan that keeps to its own rules.
func FuzzRead(f *testing.F) {
	f.Add([]byte{})
	f.Add([]byte{0x0f, 1})
	for _, shape := range []byte{0x10, 0x70, 0xd0} {
		f.Add([]byte{shape, 2, 5, 1, 'x', 5, 1, 'A', 5, 17, 'h', 't', 't', 'p', 's', ':', '/', '/', 'a', '.', 'e', 'x', 'a', 'm', 'p', 'l', 'e',
			0, 0, 0, 0, 1, 1, 2, 30, 0, 0, 0, 0, 0, 0, 0, 1, 2, 7, 60, 0, 7, 60, 2, 25, 0, 0, 0, 0, 0, 0, 0, 0})
	}
	// A listen late on the last day millis takes: already the next year
	// east of UTC.
	f.Add(append([]byte{0x0f, 1, 5, 4, 'L', 'a', 't', 'e', 5, 18, 'h', 't', 't', 'p', 's', ':', '/', '/', 'f', '.', 'e', 'x', 'a', 'm', 'p', 'l', 'e', '/',
		1, 1, 0, 0, 7, 60, 0, 7, 60, 3}, le(time.Date(2999, 12, 31, 23, 0, 0, 0, time.UTC).UnixMilli())...))
	hour := 7
	f.Add([]byte{0, 1, 5, 5, 'T', 'i', 't', 'l', 'e', 5, 24, 'h', 't', 't', 'p', 's', ':', '/', '/', 'f', '.', 'e', 'x', 'a', 'm', 'p', 'l', 'e', '/', 'a', '.', 'r', 's', 's',
		0, 0, 0, 1, 1, 1, 2, 1,
		2, 24, 1, 0, 0, 0, 0, 0, 0, 0, 1, 3, byte(hour), 60, 2, 24, 9, 0, 0, 0, 0, 0, 0, 0, byte(hour), 60, 2, 25, 9, 0, 0, 0, 0, 0, 0, 0})
	f.Add([]byte{0, 2, 5, 3, 'a', 'b', 'c', 5, 3, '1', '2', 'x', 4, 0, 0, 0, 0, 0, 0, 0xf0, 0x7f, 6, 1, 'z', 5, 2, '-', '1',
		1, 3, 5, 4, 'n', 'o', 'p', 'e', 1, 3, 2, 30, 7, 7, 3, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x7f, 7, 2, 5, 3, '1', 'e', '3'})
	f.Fuzz(func(t *testing.T, in []byte) {
		path := filepath.Join(t.TempDir(), "AntennaPodBackup.db")
		fuzzBackup(t, path, in)
		feeds, err := Read(t.Context(), path)
		if err != nil {
			t.Fatalf("Read: %v", err)
		}
		checkFeeds(t, feeds)
		for _, loc := range fuzzZones {
			checkPlan(t, feeds, Assemble(feeds, loc))
		}
	})
}

// fuzzZones are the time zones furthest from UTC either way, and UTC.
var fuzzZones = []*time.Location{time.UTC, time.FixedZone("UTC+14", 14*3600), time.FixedZone("UTC-12", -12*3600)}

// Any file at all: Read refuses it or reads it, without a panic, and what
// it reads keeps to its rules.
func FuzzReadFile(f *testing.F) {
	dir := f.TempDir()
	path := filepath.Join(dir, "seed.db")
	writeBackup(f, path, exampleFeeds()[:2])
	if seed, err := os.ReadFile(path); err == nil {
		f.Add(seed)
	}
	f.Add([]byte("SQLite format 3\x00"))
	f.Fuzz(func(t *testing.T, in []byte) {
		path := filepath.Join(t.TempDir(), "AntennaPodBackup.db")
		if err := os.WriteFile(path, in, 0o600); err != nil {
			t.Fatal(err)
		}
		feeds, err := Read(t.Context(), path)
		if err != nil {
			return
		}
		checkFeeds(t, feeds)
		checkPlan(t, feeds, Assemble(feeds, time.UTC))
	})
}

func checkFeeds(t *testing.T, feeds []Feed) {
	t.Helper()
	for _, f := range feeds {
		if f.Played > f.Episodes || f.Played < 0 {
			t.Errorf("%q: %d of %d played", f.Title, f.Played, f.Episodes)
		}
		for _, l := range append(slices.Clone(f.Listens), f.Newest) {
			if !l.IsZero() && (l.Year() < 2000 || l.Year() > 2998) {
				t.Errorf("%q: time %v", f.Title, l)
			}
		}
		for _, s := range []string{f.Title, f.URL, f.Author, f.Link} {
			if !utf8.ValidString(s) {
				t.Errorf("%q isn't UTF-8", s)
			}
		}
		if f.Title != strings.Join(strings.Fields(f.Title), " ") {
			t.Errorf("title %q not collapsed", f.Title)
		}
	}
}

func checkPlan(t *testing.T, feeds []Feed, p Plan) {
	t.Helper()
	if n := len(p.Podcasts) + len(p.Unheard) + len(p.NotWeb); n != len(feeds) {
		t.Errorf("%d feeds became %d", len(feeds), n)
	}
	for _, pc := range p.Podcasts {
		where := fmt.Sprintf("%q (%s)", pc.Title, pc.URL)
		if !pc.Web() || len(pc.Listens) == 0 {
			t.Errorf("%s: imported", where)
		}
		if pc.Title == "" {
			t.Errorf("%s: no title", where)
		}
		for _, day := range []string{pc.Started, pc.Last, pc.Finished} {
			if _, err := fuzzy.Parse(day); err != nil && day != "" {
				t.Errorf("%s: date %q: %v", where, day, err)
			}
		}
		if pc.Started == "" || pc.Started > pc.Last || (pc.Finished != "" && pc.Finished != pc.Last) {
			t.Errorf("%s: started %s, last %s, finished %s", where, pc.Started, pc.Last, pc.Finished)
		}
		if len(pc.Years) == 0 || !slices.IsSorted(pc.Years) || len(slices.Compact(slices.Clone(pc.Years))) != len(pc.Years) {
			t.Errorf("%s: years %v", where, pc.Years)
		}
		if pc.Years[0] != atoiYear(pc.Started) || pc.Years[len(pc.Years)-1] != atoiYear(pc.Last) {
			t.Errorf("%s: years %v from %s to %s", where, pc.Years, pc.Started, pc.Last)
		}
		switch pc.Status {
		case StatusDone:
			if pc.Ongoing || pc.Finished == "" {
				t.Errorf("%s: done %+v", where, pc)
			}
		case StatusInProgress, StatusPaused:
			if pc.Finished != "" || pc.Ongoing != (pc.Status == StatusInProgress) {
				t.Errorf("%s: %s %+v", where, pc.Status, pc)
			}
		default:
			t.Errorf("%s: status %q", where, pc.Status)
		}
		for _, l := range pc.Listens {
			if l.After(p.AsOf) {
				t.Errorf("%s: listen %v after the backup's time %v", where, l, p.AsOf)
			}
		}
	}
	for _, f := range p.Unheard {
		if !f.Web() || len(f.Listens) > 0 {
			t.Errorf("%q: unheard", f.Title)
		}
	}
	for _, f := range p.NotWeb {
		if f.Web() {
			t.Errorf("%q: not web", f.Title)
		}
	}
}

func atoiYear(day string) int {
	var y int
	fmt.Sscanf(day, "%d", &y)
	return y
}

func le(n int64) []byte { return binary.LittleEndian.AppendUint64(nil, uint64(n)) }
