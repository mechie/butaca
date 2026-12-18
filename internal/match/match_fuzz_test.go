package match

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/mechie/butaca/internal/antennapod"
	"github.com/mechie/butaca/internal/db/dbtest"
	"github.com/mechie/butaca/internal/jobs"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/store"
)

// everything is a fake provider whose search finds all its works of the
// type searched for, whatever the query.
type everything struct{ *fake }

func (f everything) Search(ctx context.Context, typ, query string) ([]provider.Candidate, error) {
	f.mu.Lock()
	f.searches = append(f.searches, query)
	f.mu.Unlock()
	var out []provider.Candidate
	for _, w := range f.works {
		if w.Type == typ {
			out = append(out, w.Candidate)
		}
	}
	return out, nil
}

// A podcast from an AntennaPod backup, whatever its title and feed, and
// whatever the provider answers: the match ends accepted or in review,
// no email address or feed host is searched for, an unsure title is never
// accepted, and review keeps its best few titled candidates, best first.
func FuzzMatchPodcast(f *testing.F) {
	f.Add("Harbor Talk", "https://feeds.example.com/a.rss", "Ana Ruiz", "Harbor Talk|Harbor Talk|Harbour Talk", "2020|1999|x", []byte{0, 1, 2})
	f.Add("alex@example.com", "https://private.example.com/rss?auth=1", "", "private.example.com|Night Signals", "", []byte{3})
	f.Add("", "http://www.feeds.example.com/a.rss/", "x", "|||||||||", "2024-02-30", []byte{1, 1, 1, 1, 1, 1, 1})
	f.Add("Café Talk (for a@b.co)", "https://feeds.example.com/c", "a@b.co", "Café Talk|Café Talk", "2021", []byte{2, 0})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	f.Fuzz(func(t *testing.T, title, feed, author, cands, dates string, feeds []byte) {
		ctx := t.Context()
		// A library of its own: the job queue is the database's, and
		// another worker's runner would run this one's jobs.
		d := dbtest.Migrated(t)
		st := &store.Store{DB: d}
		u, err := (&store.Shared{DB: d}).EnsureUser(ctx, "alex@example.com", "")
		if err != nil {
			t.Fatal(err)
		}
		plan := antennapod.Assemble([]antennapod.Feed{{URL: feed, Title: title, Author: author, Episodes: 1,
			Listens: []time.Time{time.Date(2025, 3, 1, 0, 0, 0, 0, time.UTC)}}}, time.UTC)
		if len(plan.Podcasts) == 0 {
			return // not a web feed
		}
		pc := plan.Podcasts[0]
		if _, err := st.ImportAntennaPod(ctx, u.ID, plan, false); err != nil {
			t.Fatalf("import: %v", err)
		}
		// Feed URLs the provider knows its works by: none, the feed
		// itself, or another.
		spellings := []string{"", feed, strings.Replace(feed, "https://", "http://www.", 1), "https://other.example.com/rss"}
		dateList := strings.Split(dates, "|")
		src := everything{&fake{id: "podcastindex", types: []string{"podcast"}}}
		for i, ct := range strings.Split(cands, "|") {
			if i >= 10 {
				break
			}
			// IDs repeat, as a provider's do across pages.
			w := work("podcastindex", fmt.Sprint(i%4), "podcast", ct, dateList[i%len(dateList)], author)
			if i < len(feeds) {
				if u := spellings[int(feeds[i])%len(spellings)]; u != "" {
					w.FeedURLs = []string{u}
				}
			}
			src.works = append(src.works, w)
		}
		q := &jobs.Queue{DB: d}
		m := &Matcher{Store: st, Shared: &store.Shared{DB: d}, Queue: q, Sources: []provider.Source{src}, Log: log}
		runner := &jobs.Runner{Queue: q, Handlers: m.Handlers(), Log: log}
		if _, err := m.QueueAll(ctx, u.ID); err != nil {
			t.Fatal(err)
		}
		for {
			ran, err := runner.RunOne(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if !ran {
				break
			}
		}
		var all []store.Match
		for _, s := range store.MatchStatuses {
			got, err := st.Matches(ctx, u.ID, s, store.Window{Limit: 10})
			if err != nil {
				t.Fatal(err)
			}
			all = append(all, got...)
		}
		if len(all) != 1 {
			t.Fatalf("%d matches for one podcast: %+v", len(all), all)
		}
		mt := all[0]
		for _, s := range src.searches {
			if provider.HasEmail(s) {
				t.Fatalf("searched for %q, which holds an email address", s)
			}
		}
		if pc.TitleFromHost && len(src.searches) > 0 {
			t.Fatalf("searched for %q, from the feed's host", src.searches)
		}
		switch mt.Status {
		case store.MatchAccepted:
			if pc.TitleScrubbed || pc.TitleFromHost {
				t.Fatalf("accepted %+v by an unsure title %q", mt, pc.Title)
			}
			if strings.TrimSpace(mt.Title) == "" {
				t.Fatalf("accepted a work with no title: %+v", mt)
			}
		case store.MatchReview:
			if len(mt.Candidates) > keepCandidates {
				t.Fatalf("%d candidates kept", len(mt.Candidates))
			}
			for i, c := range mt.Candidates {
				if strings.TrimSpace(c.Title) == "" {
					t.Fatalf("candidate with no title: %+v", mt.Candidates)
				}
				if i > 0 && c.Score > mt.Candidates[i-1].Score {
					t.Fatalf("candidates out of order: %+v", mt.Candidates)
				}
			}
		default:
			t.Fatalf("match ended %q: %+v", mt.Status, mt)
		}
	})
}
