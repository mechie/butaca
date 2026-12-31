package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
	"github.com/mechie/butaca/kit/mcp"
)

// maxImport is how many titles one import_works call takes.
const maxImport = 50

func (t *toolset) findWork(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Query, Type string
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	if !slices.Contains(store.WorkTypes, args.Type) || strings.TrimSpace(args.Query) == "" {
		return "", errors.New("give a query and a type")
	}
	sources := t.a.s.sourcesFor(args.Type)
	if len(sources) == 0 {
		return "", fmt.Errorf("no provider for %s is set up", args.Type)
	}
	if err := t.a.budgets.take(t.g.ID, lookupLimit, 1); err != nil {
		return "", err
	}
	type found struct {
		hits []provider.Candidate
		err  error
	}
	results := make([]found, len(sources))
	var wg sync.WaitGroup
	for i, src := range sources {
		wg.Go(func() {
			results[i].hits, results[i].err = safeSearch(ctx, src, args.Type, args.Query)
		})
	}
	wg.Wait()
	var b strings.Builder
	for i, r := range results {
		if r.err != nil && !errors.Is(r.err, provider.ErrNotFound) {
			fmt.Fprintf(&b, "%s: search failed\n", sources[i].ID())
			continue
		}
		var refs []store.CatalogRef
		for _, c := range r.hits {
			refs = append(refs, store.CatalogRef{Source: c.Source, ID: c.ID})
		}
		entries, err := t.st().CatalogEntries(ctx, t.g.UserID, args.Type, refs)
		if err != nil {
			return "", err
		}
		for j, c := range r.hits[:min(len(r.hits), 10)] {
			fmt.Fprintf(&b, "%s\t%s\t%s\t%s", c.Source, c.ID, c.Title, c.ReleaseDate)
			if c.Hint != "" {
				fmt.Fprintf(&b, "\t%s", c.Hint)
			}
			if entries[j] != 0 {
				fmt.Fprintf(&b, "\tin the library as entry %s", t.a.s.IDs.Encode(entries[j]))
			}
			b.WriteByte('\n')
		}
	}
	if b.Len() == 0 {
		return "Nothing found.", nil
	}
	return "source\tid\ttitle\treleased\n" + b.String(), nil
}

func (t *toolset) addWork(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Link, Source, Type, ID string
		Backlog                *bool
		RecommendedBy          []string `json:"recommended_by"`
		RecommendationNote     string   `json:"recommendation_note"`
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	backlog := args.Backlog == nil || *args.Backlog
	s, u := t.a.s, t.g.UserID
	// Before anything is looked up or added: a name not known stops it all.
	by, err := t.people(ctx, args.RecommendedBy)
	if err != nil {
		return "", err
	}
	rec := recommendation{by: by, note: strings.TrimSpace(args.RecommendationNote)}
	if len(by) == 0 && rec.note != "" {
		return "", errors.New("recommendation_note goes with recommended_by: say who said it")
	}
	if err := t.a.budgets.take(t.g.ID, lookupLimit, 1); err != nil {
		return "", err
	}
	var src provider.Source
	typ, id := args.Type, args.ID
	if args.Link != "" {
		l := sharelink.Parse(sharelink.Find(args.Link, ""))
		if src, typ, id = s.resolveLink(ctx, l); src == nil {
			return "", errors.New("no provider set up here knows that link: try find_work")
		}
	} else if src = s.source(args.Source); src == nil || !slices.Contains(src.Types(), typ) || id == "" {
		return "", errors.New("give a link, or a source, type and id from find_work")
	}
	existing, err := s.store.CatalogEntry(ctx, u, typ, src.ID(), id)
	if err != nil {
		return "", err
	}
	if existing != 0 {
		return t.already(ctx, existing, backlog, rec)
	}
	work, err := src.Fetch(ctx, typ, id)
	if err != nil {
		return "", fmt.Errorf("%s didn't answer: %w", src.ID(), err)
	}
	if alt, altID := s.animeFor(ctx, src.ID(), typ, id, work); alt != nil {
		if existing, err = s.store.CatalogEntry(ctx, u, typ, alt.ID(), altID); err != nil {
			return "", err
		}
		if existing != 0 {
			return t.already(ctx, existing, backlog, rec)
		}
		if aw, err := alt.Fetch(ctx, typ, altID); err == nil {
			src, work = alt, aw
		}
	}
	var added store.Added
	var title string // the entry's
	out, err := t.recordAs(ctx, func(ctx context.Context) (string, string, error) {
		var err error
		added, err = s.store.AddFromCatalog(ctx, u, store.CatalogFrom(typ, src.ID(), work), backlog)
		if err != nil {
			return "", "", err
		}
		if !added.Existed {
			return "add_work", work.Title, t.recommend(ctx, added.EntryID, &rec)
		}
		// Added meanwhile, by someone else's tap, or as another season.
		tool, shown, err := t.keep(ctx, added.EntryID, backlog, &rec)
		title = shown
		return tool, shown, err
	})
	if err != nil {
		return "", err
	}
	if added.Existed {
		return t.inLibrary(added.EntryID, title) + "\n" + rec.skipped() + out, nil
	}
	if added.Created && s.Refresh != nil {
		// Added: queued even if the call has ended meanwhile.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if err := s.Refresh.AfterAdd(ctx, src.ID(), typ, added.WorkID); err != nil {
			s.Log.Error("queueing work's follow-up", "work", added.WorkID, "err", err)
		}
		if work.CoverURL != "" {
			if err := s.Refresh.QueueCover(ctx, added.WorkID, work.CoverURL, work.Source); err != nil {
				s.Log.Error("queueing cover", "work", added.WorkID, "err", err)
			}
		}
	}
	return out, nil
}

// already answers adding a work the library has: its entry, put on the
// backlog if asked and not started, and who recommended it added.
func (t *toolset) already(ctx context.Context, entryID int64, backlog bool, rec recommendation) (string, error) {
	e, err := t.st().Entry(ctx, t.g.UserID, entryID)
	if err != nil {
		return "", err
	}
	if (!backlog || e.InBacklog) && len(rec.by) == 0 {
		return t.inLibrary(e.ID, e.Work.Shown()), nil
	}
	out, err := t.recordAs(ctx, func(ctx context.Context) (string, string, error) {
		return t.keep(ctx, e.ID, backlog, &rec)
	})
	if err != nil {
		return "", err
	}
	return t.inLibrary(e.ID, e.Work.Shown()) + "\n" + rec.skipped() + out, nil
}

// inLibrary says the library has a work already, as an entry.
func (t *toolset) inLibrary(entryID int64, title string) string {
	return fmt.Sprintf("Already in the library as entry %s (%s).", t.a.s.IDs.Encode(entryID), title)
}

// keep writes what adding a work the library has changes in its entry:
// it goes on the backlog, if asked, and who recommended it is noted. The
// tool is the one that tells what that did: add_recommender when nothing
// but them is new, none when nothing is.
func (t *toolset) keep(ctx context.Context, entryID int64, backlog bool, rec *recommendation) (tool, subject string, err error) {
	e, err := t.st().Entry(ctx, t.g.UserID, entryID) // as it is in the write
	if err != nil {
		return "", "", err
	}
	if err := t.recommend(ctx, e.ID, rec); err != nil {
		return "", "", err
	}
	if len(rec.already) < len(rec.by) {
		tool = "add_recommender"
	}
	if backlog && !e.InBacklog {
		if err := t.st().SetBacklog(ctx, t.g.UserID, e.ID, true); err != nil {
			return "", "", err
		}
		tool = "add_work"
	}
	return tool, e.Work.Shown(), nil
}

// recommendation is who a call says recommended an entry, and what they
// said.
type recommendation struct {
	by      []int64
	note    string
	date    fuzzy.Date
	already []string // names of those the entry had already, once written
}

// recommend writes who recommended an entry, if the call says.
func (t *toolset) recommend(ctx context.Context, entryID int64, rec *recommendation) (err error) {
	if len(rec.by) > 0 {
		rec.already, err = t.st().AddRecommenders(ctx, t.g.UserID, entryID, rec.by, rec.note, rec.date)
	}
	return err
}

// skipped tells who was there already, whose note and date a call doesn't
// change.
func (r recommendation) skipped() string {
	if len(r.already) == 0 {
		return ""
	}
	return "Already recommended by " + strings.Join(r.already, ", ") + ": left as it was, note and date too.\n"
}

func (t *toolset) addRecommender(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		entryArgs
		RecommendedBy []string `json:"recommended_by"`
		Note, Date    string
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	if len(args.RecommendedBy) == 0 {
		return "", errors.New("say who recommended it, in recommended_by")
	}
	rec := recommendation{note: strings.TrimSpace(args.Note)}
	var err error
	if strings.TrimSpace(args.Date) != "" { // else none: no date is guessed
		if rec.date, err = t.date(args.Date); err != nil {
			return "", err
		}
	}
	if rec.by, err = t.people(ctx, args.RecommendedBy); err != nil {
		return "", err
	}
	e, err := t.entry(ctx, args.EntryID, args.Title)
	if err != nil {
		return "", err
	}
	out, err := t.record(ctx, "add_recommender", func(ctx context.Context) (string, error) {
		return e.Work.Shown(), t.recommend(ctx, e.ID, &rec)
	})
	if err != nil {
		return "", err
	}
	return rec.skipped() + out, nil
}

func (t *toolset) importWorks(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Items []struct {
			Title, Type, Creator, Link string
			Year                       *int
		}
		Backlog *bool
		DryRun  bool `json:"dry_run"`
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
		return "", err
	}
	if len(args.Items) == 0 || len(args.Items) > maxImport {
		return "", fmt.Errorf("give 1 to %d items", maxImport)
	}
	s, u := t.a.s, t.g.UserID
	if s.Matcher == nil {
		return "", errors.New("matching isn't set up on this server")
	}
	backlog := args.Backlog == nil || *args.Backlog
	type item struct {
		n     store.NewEntry
		hints store.ImportHints
	}
	var todo []item
	var b strings.Builder
	have := shelves{}
	for i, it := range args.Items {
		title := strings.TrimSpace(it.Title)
		if title == "" || !slices.Contains(store.MatchTypes, it.Type) {
			return "", fmt.Errorf("item %d: give a title and one of these types: %s", i+1, strings.Join(store.MatchTypes, ", "))
		}
		year := 0
		if it.Year != nil {
			if year = *it.Year; year < 1000 || year > 2999 {
				return "", fmt.Errorf("item %d: year %d isn't a year (leave it out when unknown)", i+1, year)
			}
		}
		e, err := have.same(ctx, s.store, u, it.Type, title, year)
		if err != nil {
			return "", err
		}
		if e != nil {
			if e.ID == 0 {
				fmt.Fprintf(&b, "skipped %s: listed twice\n", title)
			} else {
				fmt.Fprintf(&b, "skipped %s: in the library as entry %s (%s)\n", title, s.IDs.Encode(e.ID), e.Work.Shown())
			}
			continue
		}
		var release fuzzy.Date
		if year > 0 {
			release = fuzzy.Date(fmt.Sprintf("%04d", year))
		}
		// Listed: a later item like it is skipped too.
		have[it.Type].add(store.Entry{Work: store.Work{Title: title, ReleaseDate: release}})
		h := store.ImportHints{Year: year, Creator: strings.TrimSpace(it.Creator), KeepApart: true}
		if l := strings.TrimSpace(it.Link); l != "" {
			h.Links = []string{l}
		}
		todo = append(todo, item{store.NewEntry{Type: it.Type, Title: title, ReleaseDate: release, Backlog: backlog}, h})
	}
	if !args.DryRun && len(todo) == 0 && !t.queuePending(ctx) {
		b.WriteString(notQueued + "\n")
	}
	if args.DryRun || len(todo) == 0 {
		for _, it := range todo {
			fmt.Fprintf(&b, "would add %s (%s) and match it\n", it.n.Title, it.n.Type)
		}
		if b.Len() == 0 {
			return "Nothing to add.", nil
		}
		return strings.TrimSpace(b.String()), nil
	}
	var raced strings.Builder
	out, err := t.record(ctx, "import_works", func(ctx context.Context) (string, error) {
		now := shelves{}
		for _, it := range todo {
			// Checked again in the write: another call may have added it.
			e, err := now.same(ctx, s.store, u, it.n.Type, it.n.Title, it.hints.Year)
			if err != nil {
				return "", err
			}
			if e != nil {
				fmt.Fprintf(&raced, "skipped %s: in the library as entry %s (%s)\n", it.n.Title, s.IDs.Encode(e.ID), e.Work.Shown())
				continue
			}
			if _, err := s.store.AddToMatch(ctx, u, it.n, it.hints); err != nil {
				return "", fmt.Errorf("%s: %w", it.n.Title, err)
			}
		}
		return "", nil
	}, spend{importLimit, len(todo)})
	if err != nil {
		return "", err
	}
	b.WriteString(raced.String())
	if !t.queuePending(ctx) {
		return b.String() + out + "\n" + notQueued, nil
	}
	return b.String() + out + "\nMatching runs in the background: sure matches are taken, doubtful ones wait in Review matches for the user.", nil
}

// notQueued says how a failed queueing is retried: the same call again
// skips the titles it added, and queues their matching, at no cost.
const notQueued = "Matching couldn't be queued yet: call import_works again with the same items to queue it."

// queuePending queues the user's pending matches: every one, not only an
// import's, so a call after one whose queueing failed queues what that
// one added. False if it failed (logged).
func (t *toolset) queuePending(ctx context.Context) bool {
	if err := t.st().GrantLive(ctx, t.g.UserID, t.g.ID); err != nil {
		return false
	}
	pending, err := t.st().PendingMatches(ctx, t.g.UserID)
	if err == nil {
		err = t.a.s.Matcher.QueueMatches(ctx, t.g.UserID, pending)
	}
	if err != nil {
		t.a.s.Log.Error("queueing an assistant's import", "err", err)
		return false
	}
	return true
}

// shelves are the user's entries by type, each read when first asked for.
type shelves map[string]shelf

// same is the user's entry of type typ that's the same work as title
// (shelf.same).
func (h shelves) same(ctx context.Context, st *store.Store, userID int64, typ, title string, year int) (*store.Entry, error) {
	if _, ok := h[typ]; !ok {
		es, err := st.EntriesOfType(ctx, userID, typ)
		if err != nil {
			return nil, err
		}
		h[typ] = newShelf(es)
	}
	return h[typ].same(title, year), nil
}

// shelf is a type's entries by folded title (titles.Fold), to find one
// that's the same work as a title fast.
type shelf map[string][]*store.Entry

func newShelf(es []store.Entry) shelf {
	s := shelf{}
	for i := range es {
		s.add(es[i])
	}
	return s
}

func (s shelf) add(e store.Entry) {
	seen := map[string]bool{}
	for _, t := range []string{e.Work.Title, e.Work.OriginalTitle, e.Work.LocalTitle} {
		if f := titleKey(t); t != "" && !seen[f] {
			seen[f] = true
			s[f] = append(s[f], &e)
		}
	}
}

// same is an entry with the title (as sameTitle compares), its year (if
// both have one) at most a year apart. Exact, not similar: a sequel's
// title differs by a number.
func (s shelf) same(title string, year int) *store.Entry {
	for _, e := range s[titleKey(title)] {
		if y := e.Work.ReleaseDate.Year(); year == 0 || y == 0 || (y-year <= 1 && year-y <= 1) {
			return e
		}
	}
	return nil
}

// titleKey is how titles compare: folded (titles.Fold), or as written
// when folding leaves nothing ("!" isn't "?").
func titleKey(t string) string {
	if f := titles.Fold(t); f != "" {
		return f
	}
	return "\x00" + strings.TrimSpace(t)
}

// sameTitle says whether title is one of the entry's titles, up to case,
// accents and punctuation.
func sameTitle(e store.Entry, title string) bool {
	want := titleKey(title)
	for _, t := range []string{e.Work.Title, e.Work.OriginalTitle, e.Work.LocalTitle} {
		if t != "" && titleKey(t) == want {
			return true
		}
	}
	return false
}
