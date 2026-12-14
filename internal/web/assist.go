package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/mcp"
	"github.com/mechie/butaca/internal/provider"
	"github.com/mechie/butaca/internal/sharelink"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
)

// The write tools of remote MCP, for a connection the user allowed to
// change the library (decision "Assistants may write, when the user
// allows it"; docs/research/mcp.md, "Writes"). They live here because
// they add works as Add does: through the app's providers, matcher and
// refresher. Each write runs through store.Record, so it is one
// transaction, listed under its connection with Undo.

// Assistant makes the write tools for a grant.
type Assistant struct {
	s       *server
	budgets budgets
}

// NewAssistant returns the write tools' maker for the app configured as
// cfg (the Config web.New gets).
func NewAssistant(cfg Config) *Assistant {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Assistant{
		s:       &server{Config: cfg, store: &store.Store{DB: cfg.DB}, shared: &store.Shared{DB: cfg.DB}},
		budgets: budgets{now: cfg.Now, m: map[string]*budget{}},
	}
}

// Grant is whose library a tool call changes, and through which
// connection.
type Grant struct {
	ID, UserID int64
}

// Limits on what one connection may do, on top of the read limits
// (docs/research/providers.md, "Assistants' budgets").
var (
	writesLimit = limit{"writes", 30, 500}
	lookupLimit = limit{"provider lookups", 10, 200}
	importLimit = limit{"imported titles", 50, 200}
)

// maxImport is how many titles one import_works call takes.
const maxImport = 50

// WriteTools lists the write tools' names, for the server's instructions.
var WriteTools = []string{"find_work", "add_work", "import_works", "start_pass", "finish_pass", "edit_pass", "delete_pass", "drop_from_backlog", "undo_action"}

// Tools returns the write tools acting for g.
func (a *Assistant) Tools(g Grant) []mcp.Tool {
	t := &toolset{a: a, g: g, p: i18n.For(i18n.Default)}
	typeProp := map[string]any{"type": "string", "enum": store.WorkTypes}
	entryProps := func(more map[string]any) map[string]any {
		props := map[string]any{
			"entry_id": map[string]any{"type": "string", "description": "Entry id, as another tool showed it."},
			"title":    map[string]any{"type": "string", "description": "The entry's title, or part of it, when there's no id; an ambiguous one lists the matches."},
			"season":   map[string]any{"type": "integer", "minimum": 1, "description": "A show's season number."},
		}
		for k, v := range more {
			props[k] = v
		}
		return props
	}
	passFields := map[string]any{
		"date":   map[string]any{"type": "string", "description": "YYYY, YYYY-MM or YYYY-MM-DD, as the user said it. Default: today (UTC); send it when retrying a call, so a retry after midnight changes nothing."},
		"score":  map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
		"notes":  map[string]any{"type": "string"},
		"with":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "People it was shared with, by name or alias; only people already in the library."},
		"format": map[string]any{"type": "string", "description": "e.g. ebook, audiobook, cinema, streaming."},
	}
	return []mcp.Tool{
		{
			Name: "find_work", Title: "Find a work to add",
			Description: "Search the providers (TMDB, AniList, Open Library…) for works to add, one type at a time. " +
				"Each line: source, id, title, year, and the entry id if it's already in the library. Add one with add_work.",
			InputSchema: object(map[string]any{
				"query": map[string]any{"type": "string"},
				"type":  typeProp,
			}, "query", "type"),
			Annotations: mcp.Writes(false, true, true),
			Call:        t.findWork,
		},
		{
			Name: "add_work", Title: "Add a work",
			Description: "Add a work to the library, by a link to its page (TMDB, IMDb, AniList, Goodreads…) or by source, type and id from find_work. " +
				"On the backlog unless backlog is false. A work already in the library isn't added again: its entry is returned, and put on the backlog if asked.",
			InputSchema: object(map[string]any{
				"link":    map[string]any{"type": "string"},
				"source":  map[string]any{"type": "string"},
				"type":    typeProp,
				"id":      map[string]any{"type": "string"},
				"backlog": map[string]any{"type": "boolean", "description": "Default true."},
			}),
			Annotations: mcp.Writes(false, true, true),
			Call:        t.addWork,
		},
		{
			Name: "import_works", Title: "Add a list of titles",
			Description: fmt.Sprintf("Add up to %d titles at once (a watchlist from another app, a director's films), as imports do: "+
				"each is added by title and matched to a provider in the background; sure matches are taken, doubtful ones wait in the review queue for the user. "+
				"Titles already in the library are skipped. dry_run says what would happen without adding anything. "+
				"Types: %s.", maxImport, strings.Join(store.MatchTypes, ", ")),
			InputSchema: object(map[string]any{
				"items": map[string]any{"type": "array", "maxItems": maxImport, "items": object(map[string]any{
					"title":   map[string]any{"type": "string"},
					"type":    map[string]any{"type": "string", "enum": store.MatchTypes},
					"year":    map[string]any{"type": "integer"},
					"creator": map[string]any{"type": "string", "description": "Director, author or studio."},
					"link":    map[string]any{"type": "string", "description": "Its page at a provider, if known: shown to the user when reviewing."},
				}, "title", "type")},
				"backlog": map[string]any{"type": "boolean", "description": "Default true."},
				"dry_run": map[string]any{"type": "boolean"},
			}, "items"),
			Annotations: mcp.Writes(false, false, true),
			Call:        t.importWorks,
		},
		{
			Name: "start_pass", Title: "Start watching, reading or playing",
			Description: "Log that the user started an entry (a show's season with season). date is when they started. Takes it off the backlog.",
			InputSchema: object(entryProps(map[string]any{"date": passFields["date"], "with": passFields["with"], "format": passFields["format"]})),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.startPass,
		},
		{
			Name: "finish_pass", Title: "Finish watching, reading or playing",
			Description: "Log that the user finished an entry (a show's season with season): its pass in progress is marked done, or a done pass is added. " +
				"date is when they finished. Give pass_id when the entry has more than one pass in progress.",
			InputSchema: object(entryProps(map[string]any{
				"pass_id": map[string]any{"type": "string"},
				"date":    passFields["date"], "score": passFields["score"], "notes": passFields["notes"], "with": passFields["with"],
			})),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.finishPass,
		},
		{
			Name: "edit_pass", Title: "Change a pass",
			Description: "Change a pass (one time the user watched, read or played something; entry lists them with their ids). Fields left out stay as they are; with replaces the companions.",
			InputSchema: object(map[string]any{
				"pass_id":  map[string]any{"type": "string"},
				"status":   map[string]any{"type": "string", "enum": store.Statuses},
				"started":  passFields["date"],
				"finished": passFields["date"],
				"score":    map[string]any{"type": "integer", "minimum": 0, "maximum": 10, "description": "0 clears it."},
				"notes":    passFields["notes"], "with": passFields["with"], "format": passFields["format"],
			}, "pass_id"),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.editPass,
		},
		{
			Name: "delete_pass", Title: "Delete a pass",
			Description: "Move a pass to the Trash (entry lists passes with their ids).",
			InputSchema: object(map[string]any{"pass_id": map[string]any{"type": "string"}}, "pass_id"),
			Annotations: mcp.Writes(true, true, false),
			Call:        t.deletePass,
		},
		{
			Name: "drop_from_backlog", Title: "Take off the backlog",
			Description: "Take an entry off the backlog. One never started (no passes, no activity) goes to the Trash.",
			InputSchema: object(map[string]any{"entry_id": entryProps(nil)["entry_id"],
				"title": map[string]any{"type": "string", "description": "The entry's full title, when there's no id."}}),
			Annotations: mcp.Writes(true, true, false),
			Call:        t.dropFromBacklog,
		},
		{
			Name: "undo_action", Title: "Undo an action",
			Description: "Undo everything one of this connection's actions did (each write tool's answer names its action id). Refused if the user changed those things since.",
			InputSchema: object(map[string]any{"action_id": map[string]any{"type": "string"}}, "action_id"),
			Annotations: mcp.Writes(true, false, false),
			Call:        t.undoAction,
		},
	}
}

func object(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props, "additionalProperties": false}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// toolset is the tools of one call: who they act for.
type toolset struct {
	a *Assistant
	g Grant
	p *i18n.Printer
}

func (t *toolset) st() *store.Store { return t.a.s.store }

// decode reads a tool's arguments, refusing unknown ones.
func decode(raw json.RawMessage, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

// id reads an id a tool showed.
func (t *toolset) id(s, what string) (int64, error) {
	if id, ok := t.a.s.IDs.Decode(strings.TrimSpace(s)); ok {
		return id, nil
	}
	return 0, fmt.Errorf("no such %s id; use one another tool showed", what)
}

// record runs a write as one action and answers with what it changed.
func (t *toolset) record(ctx context.Context, tool string, fn func(ctx context.Context) (string, error)) (string, error) {
	if err := t.a.budgets.take(t.g.ID, writesLimit, 1); err != nil {
		return "", err
	}
	id, err := t.st().Record(ctx, t.g.UserID, t.g.ID, tool, fn)
	if err != nil {
		return "", t.explain(err)
	}
	if id == 0 {
		return "Nothing changed: it was already so.", nil
	}
	out, err := t.told(ctx, id)
	if err != nil {
		// Done and committed: say so, even without the details.
		t.a.s.Log.Warn("telling an assistant's action", "action", id, "err", err)
		return fmt.Sprintf("Done. Action %s: undo_action undoes it.", t.a.s.IDs.Encode(id)), nil
	}
	return out, nil
}

// explain turns a refused write into words for the model.
func (t *toolset) explain(err error) error {
	var v *store.ValidationError
	if errors.As(err, &v) {
		return fmt.Errorf("refused: %s (%s)", t.p.T(v.Msg), v.Field)
	}
	if errors.Is(err, store.ErrNotFound) {
		return errors.New("not found: it's gone, or was never in this library")
	}
	return err
}

// told says what an action changed, as entries' histories tell it.
func (t *toolset) told(ctx context.Context, id int64) (string, error) {
	a, err := t.st().Action(ctx, t.g.UserID, id)
	if err != nil {
		return "", err
	}
	entries, err := t.st().ActionEntries(ctx, t.g.UserID, a)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s.\n", actionText(t.p, a))
	for _, e := range entries {
		fmt.Fprintf(&b, "%s (entry %s):\n", e.Title, t.a.s.IDs.Encode(e.EntryID))
		for _, c := range slices.Backward(e.Changes) {
			h := describeChange(t.p, c)
			fmt.Fprintf(&b, "  %s\n", h.Text)
			for _, d := range h.Details {
				fmt.Fprintf(&b, "    %s\n", d)
			}
		}
	}
	fmt.Fprintf(&b, "Action %s: undo_action undoes it.", t.a.s.IDs.Encode(id))
	return b.String(), nil
}

// entry finds the entry a call names: by id, else by title, refusing an
// ambiguous title with the candidates. With exact, a title must be the
// entry's own, not part of it: for what goes to the Trash.
func (t *toolset) entry(ctx context.Context, rawID, title string, exact bool) (store.Entry, error) {
	u := t.g.UserID
	if rawID != "" {
		id, err := t.id(rawID, "entry")
		if err != nil {
			return store.Entry{}, err
		}
		e, err := t.st().Entry(ctx, u, id)
		return e, t.explain(err)
	}
	if strings.TrimSpace(title) == "" {
		return store.Entry{}, errors.New("give entry_id or title")
	}
	found, err := t.st().Similar(ctx, u, "", title, 10)
	if err != nil {
		return store.Entry{}, err
	}
	same := slices.DeleteFunc(slices.Clone(found), func(e store.Entry) bool {
		return !sameTitle(e, title)
	})
	if len(same) == 1 || exact {
		found = same
	}
	switch len(found) {
	case 0:
		return store.Entry{}, fmt.Errorf("no entry titled %q in the library: search_library finds entries, find_work works to add", title)
	case 1:
		return t.st().Entry(ctx, u, found[0].ID)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%q matches several entries; call again with entry_id:\n", title)
	for _, e := range found {
		fmt.Fprintf(&b, "%s\t%s\t%s\t%s\n", t.a.s.IDs.Encode(e.ID), e.Work.Shown(), e.Work.ReleaseDate, e.Work.Type)
	}
	return store.Entry{}, errors.New(strings.TrimSpace(b.String()))
}

// seasonNumbered finds a show's season by number; 0 is none.
func seasonNumbered(e store.Entry, n int) (int64, error) {
	if n == 0 {
		return 0, nil
	}
	if e.Work.Type != "show" {
		return 0, fmt.Errorf("%s isn't a show: leave season out", e.Work.Shown())
	}
	for _, s := range e.Seasons {
		if s.SortIndex == n {
			return s.ID, nil
		}
	}
	return 0, fmt.Errorf("%s has no season %d here (%d known)", e.Work.Shown(), n, len(e.Seasons))
}

// people checks that every name is someone in the library (a name or an
// alias): a pass never makes a person, as people have no Undo.
func (t *toolset) people(ctx context.Context, names []string) ([]string, error) {
	if len(names) == 0 {
		return nil, nil
	}
	all, err := t.st().People(ctx, t.g.UserID)
	if err != nil {
		return nil, err
	}
	var unknown []string
	for _, n := range names {
		if !slices.ContainsFunc(all, func(p store.PersonSummary) bool {
			return asciiFold(p.Name) == asciiFold(n) || slices.ContainsFunc(p.Aliases, func(a string) bool { return asciiFold(a) == asciiFold(n) })
		}) {
			unknown = append(unknown, n)
		}
	}
	if len(unknown) == 0 {
		return names, nil
	}
	var known []string
	for _, p := range all {
		known = append(known, p.Name)
	}
	return nil, fmt.Errorf("not people in the library: %s. Known: %s. The user adds people in Butaca",
		strings.Join(unknown, ", "), strings.Join(known, ", "))
}

// asciiFold lowers ASCII letters only, as SQLite's NOCASE compares the
// names a pass's people are resolved by.
func asciiFold(s string) string {
	return strings.Map(func(r rune) rune {
		if 'A' <= r && r <= 'Z' {
			return r + 'a' - 'A'
		}
		return r
	}, s)
}

// date reads a date argument; "" is today.
func (t *toolset) date(s string) (fuzzy.Date, error) {
	if strings.TrimSpace(s) == "" {
		return fuzzy.DayOf(t.a.s.now().UTC()), nil
	}
	d, err := fuzzy.Parse(strings.TrimSpace(s))
	if err != nil {
		return "", fmt.Errorf("date %q: want YYYY, YYYY-MM or YYYY-MM-DD", s)
	}
	return d, nil
}

func (t *toolset) findWork(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		Query, Type string
	}
	if err := decode(raw, &args); err != nil {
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
	}
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	backlog := args.Backlog == nil || *args.Backlog
	s, u := t.a.s, t.g.UserID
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
		return t.already(ctx, existing, backlog)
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
			return t.already(ctx, existing, backlog)
		}
		if aw, err := alt.Fetch(ctx, typ, altID); err == nil {
			src, work = alt, aw
		}
	}
	var added store.Added
	out, err := t.record(ctx, "add_work", func(ctx context.Context) (string, error) {
		var err error
		added, err = s.store.AddFromCatalog(ctx, u, store.CatalogFrom(typ, src.ID(), work), backlog)
		if err != nil || !added.Existed || !backlog {
			return work.Title, err
		}
		// Added meanwhile, by someone else's tap: still put it on the backlog.
		e, err := s.store.Entry(ctx, u, added.EntryID)
		if err != nil || e.InBacklog {
			return work.Title, err
		}
		return work.Title, s.store.SetBacklog(ctx, u, e.ID, true)
	})
	if err != nil {
		return "", err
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
// backlog if asked and not started.
func (t *toolset) already(ctx context.Context, entryID int64, backlog bool) (string, error) {
	e, err := t.st().Entry(ctx, t.g.UserID, entryID)
	if err != nil {
		return "", err
	}
	note := fmt.Sprintf("Already in the library as entry %s (%s).", t.a.s.IDs.Encode(e.ID), e.Work.Shown())
	if !backlog || e.InBacklog {
		return note, nil
	}
	out, err := t.record(ctx, "add_work", func(ctx context.Context) (string, error) {
		return e.Work.Shown(), t.st().SetBacklog(ctx, t.g.UserID, e.ID, true)
	})
	return note + "\n" + out, err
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
	if err := decode(raw, &args); err != nil {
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
	have := map[string]shelf{}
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
		if _, ok := have[it.Type]; !ok {
			es, err := s.store.EntriesOfType(ctx, u, it.Type)
			if err != nil {
				return "", err
			}
			have[it.Type] = newShelf(es)
		}
		if e := have[it.Type].same(title, year); e != nil {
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
	if err := t.a.budgets.take(t.g.ID, importLimit, len(todo)); err != nil {
		return "", err
	}
	var raced strings.Builder
	out, err := t.record(ctx, "import_works", func(ctx context.Context) (string, error) {
		now := map[string]shelf{}
		for _, it := range todo {
			// Checked again in the write: another call may have added it.
			if _, ok := now[it.n.Type]; !ok {
				es, err := s.store.EntriesOfType(ctx, u, it.n.Type)
				if err != nil {
					return "", err
				}
				now[it.n.Type] = newShelf(es)
			}
			if e := now[it.n.Type].same(it.n.Title, it.hints.Year); e != nil {
				fmt.Fprintf(&raced, "skipped %s: in the library as entry %s (%s)\n", it.n.Title, s.IDs.Encode(e.ID), e.Work.Shown())
				continue
			}
			if _, err := s.store.AddToMatch(ctx, u, it.n, it.hints); err != nil {
				return "", fmt.Errorf("%s: %w", it.n.Title, err)
			}
		}
		return "", nil
	})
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
		if f := titles.Fold(t); t != "" && !seen[f] {
			seen[f] = true
			s[f] = append(s[f], &e)
		}
	}
}

// same is an entry with the title (as sameTitle compares), its year (if
// both have one) at most a year apart. Exact, not similar: a sequel's
// title differs by a number.
func (s shelf) same(title string, year int) *store.Entry {
	for _, e := range s[titles.Fold(title)] {
		if y := e.Work.ReleaseDate.Year(); year == 0 || y == 0 || (y-year <= 1 && year-y <= 1) {
			return e
		}
	}
	return nil
}

// sameTitle says whether title is one of the entry's titles, up to case,
// accents and punctuation.
func sameTitle(e store.Entry, title string) bool {
	want := titles.Fold(title)
	for _, t := range []string{e.Work.Title, e.Work.OriginalTitle, e.Work.LocalTitle} {
		if t != "" && titles.Fold(t) == want {
			return true
		}
	}
	return false
}

type passArgs struct {
	EntryID string `json:"entry_id"`
	Title   string
	Season  int
	PassID  string `json:"pass_id"`
	Date    string
	Score   int
	Notes   string
	With    []string
	Format  string
}

func (t *toolset) startPass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args passArgs
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	e, err := t.entry(ctx, args.EntryID, args.Title, false)
	if err != nil {
		return "", err
	}
	in := store.PassInput{Status: "in_progress", Format: args.Format}
	if in.SeasonID, err = seasonNumbered(e, args.Season); err != nil {
		return "", err
	}
	if in.Started, err = t.date(args.Date); err != nil {
		return "", err
	}
	if in.Companions, err = t.people(ctx, args.With); err != nil {
		return "", err
	}
	return t.record(ctx, "start_pass", func(ctx context.Context) (string, error) {
		// Again in the write: someone renamed or trashed meanwhile would be made anew.
		if _, err := t.people(ctx, in.Companions); err != nil {
			return "", err
		}
		// Idempotent: the same start again changes nothing. Checked in the
		// write, so two calls at once can't both add it.
		passes, err := t.st().Passes(ctx, t.g.UserID, e.ID)
		if err != nil || slices.ContainsFunc(passes, func(p store.Pass) bool {
			return p.Status == "in_progress" && p.SeasonID == in.SeasonID && p.Started == in.Started
		}) {
			return "", err
		}
		_, err = t.st().AddPass(ctx, t.g.UserID, e.ID, in)
		return e.Work.Shown(), err
	})
}

func (t *toolset) finishPass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args passArgs
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	e, err := t.entry(ctx, args.EntryID, args.Title, false)
	if err != nil {
		return "", err
	}
	seasonID, err := seasonNumbered(e, args.Season)
	if err != nil {
		return "", err
	}
	finished, err := t.date(args.Date)
	if err != nil {
		return "", err
	}
	with, err := t.people(ctx, args.With)
	if err != nil {
		return "", err
	}
	var passID int64
	if args.PassID != "" {
		if passID, err = t.id(args.PassID, "pass"); err != nil {
			return "", err
		}
	}
	// Chosen in the write, from the passes as they are then; a retry
	// changes nothing and records nothing.
	return t.record(ctx, "finish_pass", func(ctx context.Context) (string, error) {
		// Again in the write: someone renamed or trashed meanwhile would be made anew.
		if _, err := t.people(ctx, with); err != nil {
			return "", err
		}
		passes, err := t.st().Passes(ctx, t.g.UserID, e.ID)
		if err != nil {
			return "", err
		}
		plan, err := planFinish(passes, seasonID, args.Season != 0, passID, finished)
		switch {
		case err != nil:
			return "", err
		case plan.retry:
			return "", nil
		case len(plan.several) > 0:
			var b strings.Builder
			b.WriteString("several passes are in progress; call again with pass_id:\n")
			for _, p := range plan.several {
				fmt.Fprintf(&b, "%s\tstarted %s\t%s\n", t.a.s.IDs.Encode(p.ID), p.Started, p.SeasonTitle)
			}
			return "", errors.New(strings.TrimSpace(b.String()))
		case plan.pass == nil:
			_, err := t.st().AddPass(ctx, t.g.UserID, e.ID, store.PassInput{
				SeasonID: seasonID, Status: "done", Finished: finished, Score: args.Score, Notes: args.Notes, Companions: with,
			})
			return e.Work.Shown(), err
		}
		in := plan.pass.Input()
		in.Status, in.Ongoing, in.Finished = "done", false, finished
		if args.Score != 0 {
			in.Score = args.Score
		}
		if args.Notes != "" {
			in.Notes = args.Notes
		}
		in.Companions, in.KeepCompanions = with, args.With == nil
		return e.Work.Shown(), t.st().UpdatePass(ctx, t.g.UserID, plan.pass.ID, in)
	})
}

// finishPlan is what finish_pass does with an entry's passes: finish
// pass, or add a finished one if nil; nothing if retry (the same call
// again); or ask which of several in progress.
type finishPlan struct {
	pass    *store.Pass
	retry   bool
	several []store.Pass
}

// planFinish chooses the pass to finish: the one named, else the one in
// progress in the season named, or in any season if none is.
func planFinish(passes []store.Pass, season int64, seasonNamed bool, passID int64, finished fuzzy.Date) (finishPlan, error) {
	isOpen := func(p store.Pass) bool { return p.Status == "in_progress" || p.Status == "paused" }
	done := func(p store.Pass) bool { return p.Status == "done" && p.Finished == finished }
	if passID != 0 {
		i := slices.IndexFunc(passes, func(p store.Pass) bool { return p.ID == passID })
		switch {
		case i < 0 || seasonNamed && passes[i].SeasonID != season:
			return finishPlan{}, errors.New("that pass isn't one of this entry's (and season's)")
		case done(passes[i]):
			return finishPlan{retry: true}, nil
		case !isOpen(passes[i]):
			return finishPlan{}, errors.New("that pass isn't in progress: edit_pass changes it")
		}
		return finishPlan{pass: &passes[i]}, nil
	}
	inSeason := func(p store.Pass) bool { return !seasonNamed || p.SeasonID == season }
	var open []store.Pass
	for _, p := range passes {
		if inSeason(p) && isOpen(p) {
			open = append(open, p)
		}
	}
	switch {
	case len(open) > 1:
		return finishPlan{several: open}, nil
	case len(open) == 1:
		return finishPlan{pass: &open[0]}, nil
	}
	return finishPlan{retry: slices.ContainsFunc(passes, func(p store.Pass) bool { return inSeason(p) && done(p) })}, nil
}

func (t *toolset) pass(ctx context.Context, raw string) (store.Pass, store.Entry, error) {
	id, err := t.id(raw, "pass")
	if err != nil {
		return store.Pass{}, store.Entry{}, err
	}
	p, err := t.st().Pass(ctx, t.g.UserID, id)
	if err != nil {
		return p, store.Entry{}, t.explain(err)
	}
	e, err := t.st().Entry(ctx, t.g.UserID, p.EntryID)
	return p, e, err
}

func (t *toolset) editPass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		PassID                                   string `json:"pass_id"`
		Status, Started, Finished, Notes, Format *string
		Score                                    *int
		With                                     []string
	}
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	p, e, err := t.pass(ctx, args.PassID)
	if err != nil {
		return "", err
	}
	// Check what was asked first; apply it to the pass as it is inside
	// the write, so a field the user just saved and the call leaves out
	// stays.
	var dates [2]*fuzzy.Date
	for i, v := range []*string{args.Started, args.Finished} {
		if v == nil {
			continue
		}
		d := fuzzy.Date("")
		if *v != "" {
			if d, err = t.date(*v); err != nil {
				return "", err
			}
		}
		dates[i] = &d
	}
	var with []string
	if args.With != nil {
		if with, err = t.people(ctx, args.With); err != nil {
			return "", err
		}
		if with == nil {
			with = []string{}
		}
	}
	return t.record(ctx, "edit_pass", func(ctx context.Context) (string, error) {
		// Again in the write: someone renamed or trashed meanwhile would be made anew.
		if _, err := t.people(ctx, with); err != nil {
			return "", err
		}
		now, err := t.st().Pass(ctx, t.g.UserID, p.ID)
		if err != nil {
			return "", err
		}
		in := now.Input()
		for dst, v := range map[*string]*string{&in.Status: args.Status, &in.Notes: args.Notes, &in.Format: args.Format} {
			if v != nil {
				*dst = *v
			}
		}
		if dates[0] != nil {
			in.Started = *dates[0]
		}
		if dates[1] != nil {
			in.Finished = *dates[1]
		}
		if args.Score != nil {
			in.Score = *args.Score
		}
		in.Companions, in.KeepCompanions = with, with == nil
		return e.Work.Shown(), t.st().UpdatePass(ctx, t.g.UserID, p.ID, in)
	})
}

func (t *toolset) deletePass(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		PassID string `json:"pass_id"`
	}
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	p, e, err := t.pass(ctx, args.PassID)
	if err != nil {
		return "", err
	}
	return t.record(ctx, "delete_pass", func(ctx context.Context) (string, error) {
		return e.Work.Shown(), t.st().TrashPass(ctx, t.g.UserID, p.ID)
	})
}

func (t *toolset) dropFromBacklog(ctx context.Context, raw json.RawMessage) (string, error) {
	var args passArgs
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	if args.Season != 0 || args.PassID != "" || args.Date != "" || args.Score != 0 || args.Notes != "" || args.With != nil || args.Format != "" {
		return "", errors.New("give only entry_id or title")
	}
	e, err := t.entry(ctx, args.EntryID, args.Title, true)
	if err != nil {
		return "", err
	}
	if !e.InBacklog {
		return "Nothing changed: it isn't on the backlog.", nil
	}
	return t.record(ctx, "drop_from_backlog", func(ctx context.Context) (string, error) {
		// As it is in the write: the user may have just taken it off.
		if now, err := t.st().Entry(ctx, t.g.UserID, e.ID); err != nil || !now.InBacklog {
			return "", err
		}
		if err := t.st().SetBacklog(ctx, t.g.UserID, e.ID, false); err != nil {
			return "", err
		}
		passes, err := t.st().Passes(ctx, t.g.UserID, e.ID)
		if err != nil {
			return "", err
		}
		activity, err := t.st().Activities(ctx, t.g.UserID, e.ID)
		if err != nil {
			return "", err
		}
		if len(passes) == 0 && len(activity) == 0 {
			return e.Work.Shown(), t.st().TrashEntry(ctx, t.g.UserID, e.ID)
		}
		return e.Work.Shown(), nil
	})
}

func (t *toolset) undoAction(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		ActionID string `json:"action_id"`
	}
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	id, err := t.id(args.ActionID, "action")
	if err != nil {
		return "", err
	}
	a, err := t.st().Action(ctx, t.g.UserID, id)
	if errors.Is(err, store.ErrNotFound) || err == nil && a.GrantID != t.g.ID {
		return "", errors.New("no such action of this connection's")
	}
	if err != nil {
		return "", err
	}
	if a.Undone() {
		return "Nothing changed: it was undone already.", nil
	}
	if err := t.a.budgets.take(t.g.ID, writesLimit, 1); err != nil {
		return "", err
	}
	err = t.st().UndoAction(ctx, t.g.UserID, id, store.UndoneByAssistant)
	if errors.Is(err, store.ErrNotFound) {
		return "Nothing changed: it was undone already.", nil // just now, by another call
	}
	if err != nil {
		return "", t.explain(err)
	}
	return "Undone: " + actionText(t.p, a) + ".", nil
}

// limit is a budget a connection spends: so many a minute and a day.
type limit struct {
	what           string
	perMinute, day int
}

// budgets count what each grant spent, in memory like the read limits
// (decision "Rate limits in memory"): a restart forgives.
type budgets struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]*budget
}

type budget struct {
	minute, day     time.Time // when each window started
	inMinute, inDay int
}

// take spends n of grant's l, or says when to try again.
func (b *budgets) take(grant int64, l limit, n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := fmt.Sprint(grant, l.what)
	now := b.now()
	c, ok := b.m[key]
	if !ok {
		c = &budget{minute: now, day: now}
		b.m[key] = c
	}
	if now.Sub(c.minute) >= time.Minute {
		c.minute, c.inMinute = now, 0
	}
	if now.Sub(c.day) >= 24*time.Hour {
		c.day, c.inDay = now, 0
	}
	switch {
	case c.inDay+n > l.day:
		return fmt.Errorf("this connection's %s for today are spent (%d a day): try again after %s UTC",
			l.what, l.day, c.day.Add(24*time.Hour).UTC().Format("15:04"))
	case c.inMinute+n > l.perMinute:
		return fmt.Errorf("too many %s this minute (%d a minute): try again in a minute", l.what, l.perMinute)
	}
	c.inMinute += n
	c.inDay += n
	return nil
}
