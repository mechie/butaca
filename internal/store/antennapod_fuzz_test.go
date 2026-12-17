package store

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/db/dbtest"
)

// fuzzFeeds reads feeds out of fuzz input: URLs and titles that often
// collide (the same feed written two ways, two feeds with one title),
// titles that are blank or an email address, and listens across years.
func fuzzFeeds(in []byte) (feeds []antennapod.Feed, library []string, own byte) {
	if len(in) > 0 {
		own = in[len(in)-1] // read first, so that short inputs set it too
	}
	next := func() byte {
		if len(in) == 0 {
			return 0
		}
		b := in[0]
		in = in[1:]
		return b
	}
	text := func() string {
		n := int(next() % 12)
		n = min(n, len(in))
		s := string(in[:n])
		in = in[n:]
		return s
	}
	urls := []string{"https://feeds.example.com/a.rss", "http://www.feeds.example.com/a.rss/", "https://feeds.example.com/b.rss",
		"https://feeds.example.com/a.rss?key=1", "antennapod_local:content://folder", "https://feeds.example.com/",
		"https://FEEDS.example.com.:443/a.rss", "https://private.example.com/rss/1?auth=a", "https://private.example.com/rss/2?auth=b",
		"https://feeds.example.com/c%2fd", "http://feeds.example.com:80/c%2Fd"}
	titleOf := []string{"Harbor Talk", "harbor  talk", "", " ", "host@example.com", "Night Signals", "L'Hivern", "Café Talk", "CAFE\u0301 TALK"}
	for range next() % 6 {
		f := antennapod.Feed{URL: urls[int(next())%len(urls)], Title: titleOf[int(next())%len(titleOf)], State: int(next() % 3)}
		if b := next(); b%4 == 0 {
			f.URL += text()
		} else if b%4 == 1 {
			f.Title += text()
		}
		f.Author, f.Link = text(), text()
		f.Episodes = int(next() % 4)
		f.Played = min(int(next()%4), f.Episodes)
		base := time.Date(2000+int(next()%30), time.Month(1+next()%12), 1+int(next()%28), int(next()%24), 0, 0, 0, time.UTC)
		if next()%2 == 0 {
			f.Newest = base
		}
		for range next() % 4 {
			f.Listens = append(f.Listens, base.Add(time.Duration(next())*24*time.Hour))
		}
		feeds = append(feeds, f)
	}
	for range next() % 3 {
		library = append(library, titleOf[int(next())%len(titleOf)]+text())
	}
	return feeds, library, own
}

// Whatever a backup's feeds hold, importing their plan, after an older
// backup's, never fails a constraint, a dry run says what the import
// then does, importing the same plan again adds nothing, and the rollback
// takes back every entry the imports made but those the user logged a
// pass on, and every row the imports added.
func FuzzImportAntennaPod(f *testing.F) {
	f.Add([]byte{3, 0, 0, 0, 2, 0, 0, 3, 3, 1, 5, 9, 10, 0, 2, 1, 2, 1, 1, 0, 0, 0, 1, 5, 5, 3, 0, 0, 0, 1, 1, 2, 3, 1})
	f.Add([]byte{5, 4, 3, 0, 1, 4, 'x', '@', 'y', 0, 0, 1, 1, 0, 0, 0, 0, 0, 1, 1, 2, 4, 0, 0, 0, 0, 1, 1, 2, 9, 0, 1, 2, 3})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, in []byte) {
		ctx := t.Context()
		s := &Store{DB: dbtest.Migrated(t)}
		u := user(t, s, "alex@example.com")
		feeds, library, own := fuzzFeeds(in)
		for _, title := range library {
			if strings.TrimSpace(title) != "" {
				must[int64](t)(s.AddEntry(ctx, u, NewEntry{Type: "podcast", Title: title}))
			}
		}
		// An older backup first, holding some of the feeds and fewer
		// listens, in another time zone: the newer one then adds to it.
		var older []antennapod.Feed
		for i, fd := range feeds {
			if i%2 == 0 {
				fd.Listens = fd.Listens[:len(fd.Listens)/2]
				older = append(older, fd)
			}
		}
		if _, err := s.ImportAntennaPod(ctx, u, antennapod.Assemble(older, time.FixedZone("UTC+14", 14*3600)), false); err != nil {
			t.Fatalf("older import: %v", err)
		}
		plan := antennapod.Assemble(feeds, time.UTC)
		dry, err := s.ImportAntennaPod(ctx, u, plan, true)
		if err != nil {
			t.Fatalf("dry run: %v\nplan %+v", err, plan)
		}
		rep, err := s.ImportAntennaPod(ctx, u, plan, false)
		if err != nil {
			t.Fatalf("import: %v\nplan %+v", err, plan)
		}
		// A podcast titled as an entry already there, however its case,
		// spacing or accents are written, is found.
		for i, pc := range rep.Podcasts {
			if pc.Found == "new" && !plan.Podcasts[i].TitleFromHost && slices.ContainsFunc(library, func(l string) bool {
				return strings.TrimSpace(l) != "" && normTitle(l) == normTitle(pc.Title)
			}) {
				t.Fatalf("%q is new, though the library has it", pc.Title)
			}
		}
		// However many spellings of a feed's URL the backups held, an
		// entry counts a year once.
		var twice int
		check(t, s.DB.QueryRowContext(ctx, `SELECT count(*) FROM (SELECT 1 FROM activity a JOIN library_entries e ON e.id = a.entry_id
			WHERE e.user_id = ? AND a.deleted_at IS NULL AND a.source_ref LIKE 'antennapod:%'
			GROUP BY a.entry_id, a.date HAVING count(*) > 1)`, u).Scan(&twice))
		if twice > 0 {
			t.Fatalf("%d entries count a year twice", twice)
		}
		if !reflect.DeepEqual(dry, rep) {
			t.Fatalf("dry run %+v, import %+v", dry, rep)
		}
		again, err := s.ImportAntennaPod(ctx, u, plan, false)
		if err != nil {
			t.Fatal(err)
		}
		if again.NewEntries+again.NewPasses+again.NewYears+again.Filled != 0 {
			t.Fatalf("again %+v after %+v", again, rep)
		}
		// The user logs passes of their own on some of the entries the
		// import made: the rollback keeps those, without the import's rows.
		made, err := queryList(ctx, s.DB, func(r scanner) (int64, error) {
			var id int64
			return id, r.Scan(&id)
		}, `SELECT id FROM library_entries WHERE user_id = ? AND deleted_at IS NULL AND source_ref LIKE 'antennapod:%' ORDER BY id`, u)
		check(t, err)
		var mine int
		for i, id := range made {
			if i < 8 && own&(1<<i) != 0 {
				must[int64](t)(s.AddPass(ctx, u, id, PassInput{Status: "done", Started: "2026"}))
				mine++
			}
		}
		entries, _, kept, err := s.RollbackAntennaPod(ctx, u)
		if err != nil {
			t.Fatal(err)
		}
		if entries != len(made)-mine || kept != mine {
			t.Fatalf("rolled back %d entries, kept %d; made %d, %d with passes of the user's", entries, kept, len(made), mine)
		}
		var left int
		check(t, s.DB.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM passes p JOIN library_entries e ON e.id = p.entry_id
				WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND p.deleted_at IS NULL AND p.source_ref LIKE 'antennapod:%')
			+ (SELECT count(*) FROM activity a JOIN library_entries e ON e.id = a.entry_id
				WHERE e.user_id = ?1 AND e.deleted_at IS NULL AND a.deleted_at IS NULL AND a.source_ref LIKE 'antennapod:%')`, u).Scan(&left))
		if left != 0 {
			t.Fatalf("%d of the import's rows left after the rollback", left)
		}
	})
}
