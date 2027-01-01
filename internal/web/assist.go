package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/internal/titles"
	"github.com/mechie/butaca/kit/mcp"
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

// WriteTools lists the write tools' names, for the server's instructions.
var WriteTools = []string{"find_work", "add_work", "import_works", "start_pass", "finish_pass", "edit_pass", "delete_pass", "take_off_backlog", "add_recommender", "set_owned", "undo_action"}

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
		"date":     map[string]any{"type": "string", "description": "YYYY, YYYY-MM or YYYY-MM-DD, as the user said it. Default: today (UTC); send it when retrying a call, so a retry after midnight changes nothing."},
		"score":    map[string]any{"type": "integer", "minimum": 1, "maximum": 10},
		"no_score": map[string]any{"type": "boolean", "description": "true: the user said they don't want to score it, so it's no longer left to rate."},
		"notes":    map[string]any{"type": "string"},
		"with":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "People it was shared with, by name or alias; only people already in the library."},
		"format":   map[string]any{"type": "string", "description": "e.g. ebook, audiobook, cinema, streaming."},
	}
	recommendedBy := map[string]any{"type": "array", "maxItems": store.MaxPeople, "items": map[string]any{"type": "string"},
		"description": "People who recommended it to the user, by name or alias. Only people already in the library: anyone else is refused, and nothing changes."}
	return []mcp.Tool{
		{
			Name: "find_work", Title: "Find a work to add",
			Description: "Search the providers (TMDB, AniList, Open Library…) for works to add, one type at a time. " +
				"Each line: source, id, title, year, and the entry id if it's already in the library. Add one with add_work.",
			InputSchema: mcp.Schema(map[string]any{
				"query": map[string]any{"type": "string"},
				"type":  typeProp,
			}, "query", "type"),
			Annotations: mcp.Writes(false, true, true),
			Call:        t.findWork,
		},
		{
			Name: "add_work", Title: "Add a work",
			Description: "Add a work to the library, by a link to its page on TMDB, IMDb or AniList, or by source, type and id from find_work (which finds what other sites' links name). " +
				"On the backlog unless backlog is false. When the user says who recommended it, say so in recommended_by. " +
				"A work already in the library isn't added again: its entry is returned, put on the backlog if asked, and its recommenders added.",
			InputSchema: mcp.Schema(map[string]any{
				"link":                map[string]any{"type": "string"},
				"source":              map[string]any{"type": "string"},
				"type":                typeProp,
				"id":                  map[string]any{"type": "string"},
				"backlog":             map[string]any{"type": "boolean", "description": "Default true."},
				"recommended_by":      recommendedBy,
				"recommendation_note": map[string]any{"type": "string", "description": "What they said about it, if the user told you."},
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
			InputSchema: mcp.Schema(map[string]any{
				"items": map[string]any{"type": "array", "maxItems": maxImport, "items": mcp.Schema(map[string]any{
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
			InputSchema: mcp.Schema(entryProps(map[string]any{"date": passFields["date"], "with": passFields["with"], "format": passFields["format"]})),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.startPass,
		},
		{
			Name: "finish_pass", Title: "Finish watching, reading or playing",
			Description: "Log that the user finished an entry (a show's season with season): its pass in progress is marked done, or a done pass is added. " +
				"date is when they finished. Give pass_id when the entry has more than one pass in progress.",
			InputSchema: mcp.Schema(entryProps(map[string]any{
				"pass_id": map[string]any{"type": "string"},
				"date":    passFields["date"], "score": passFields["score"], "no_score": passFields["no_score"], "notes": passFields["notes"], "with": passFields["with"],
			})),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.finishPass,
		},
		{
			Name: "edit_pass", Title: "Change a pass",
			Description: "Change a pass (one time the user watched, read or played something; entry lists them with their ids). Fields left out stay as they are; with replaces the companions.",
			InputSchema: mcp.Schema(map[string]any{
				"pass_id":  map[string]any{"type": "string"},
				"status":   map[string]any{"type": "string", "enum": store.Statuses},
				"started":  passFields["date"],
				"finished": passFields["date"],
				"score":    map[string]any{"type": "integer", "minimum": 0, "maximum": 10, "description": "0 clears it, leaving the pass to rate."},
				"no_score": passFields["no_score"],
				"notes":    passFields["notes"], "with": passFields["with"], "format": passFields["format"],
			}, "pass_id"),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.editPass,
		},
		{
			Name: "delete_pass", Title: "Delete a pass",
			Description: "Move a pass to the Trash (entry lists passes with their ids).",
			InputSchema: mcp.Schema(map[string]any{"pass_id": map[string]any{"type": "string"}}, "pass_id"),
			Annotations: mcp.Writes(true, true, false),
			Call:        t.deletePass,
		},
		{
			Name: "take_off_backlog", Title: "Take off the backlog",
			Description: "Take an entry off the backlog; it stays in the library.",
			InputSchema: mcp.Schema(map[string]any{"entry_id": entryProps(nil)["entry_id"],
				"title": map[string]any{"type": "string", "description": "The entry's full title, when there's no id."}}),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.takeOffBacklog,
		},
		{
			Name: "add_recommender", Title: "Say who recommended a title",
			Description: "Record who recommended an entry in the library to the user (\"Alex says I should watch this\"). This isn't for your own suggestions. " +
				"For a work not in the library yet, use add_work with recommended_by. Someone it already says recommended it stays as they are, note and date too. " +
				"If a name isn't found, tell the user: only they can add people, in Butaca.",
			InputSchema: mcp.Schema(map[string]any{
				"entry_id":       entryProps(nil)["entry_id"],
				"title":          entryProps(nil)["title"],
				"recommended_by": recommendedBy,
				"note":           map[string]any{"type": "string", "description": "What they said about it, if the user told you."},
				"date":           map[string]any{"type": "string", "description": "When they recommended it: YYYY, YYYY-MM or YYYY-MM-DD, only if the user said."},
			}, "recommended_by"),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.addRecommender,
		},
		{
			Name: "set_owned", Title: "Say where games are owned",
			Description: fmt.Sprintf("Mark up to %d games in the library as owned on a store, as when the user lists what they have there. "+
				"Those already owned there stay as they are. A title that isn't in the library, or that several games have, is listed and left out: "+
				"call again with their entry_ids. dry_run says what would change.", maxOwned),
			InputSchema: mcp.Schema(map[string]any{
				"store":     map[string]any{"type": "string", "enum": store.Services, "description": "physical: a disc or cartridge."},
				"titles":    map[string]any{"type": "array", "maxItems": maxOwned, "items": map[string]any{"type": "string"}, "description": "Full titles."},
				"entry_ids": map[string]any{"type": "array", "maxItems": maxOwned, "items": map[string]any{"type": "string"}, "description": "Entry ids, as another tool showed them."},
				"platform":  map[string]any{"type": "string", "description": "Only for physical: the console, e.g. Switch. Replaces the one known, if any."},
				"dry_run":   map[string]any{"type": "boolean"},
			}, "store"),
			Annotations: mcp.Writes(false, true, false),
			Call:        t.setOwned,
		},
		{
			Name: "undo_action", Title: "Undo an action",
			Description: "Undo everything one of this connection's actions did (each write tool's answer names its action id). Refused if the user changed those things since.",
			InputSchema: mcp.Schema(map[string]any{"action_id": map[string]any{"type": "string"}}, "action_id"),
			Annotations: mcp.Writes(true, false, false),
			Call:        t.undoAction,
		},
	}
}

// toolset is the tools of one call: who they act for.
type toolset struct {
	a *Assistant
	g Grant
	p *i18n.Printer
}

func (t *toolset) st() *store.Store { return t.a.s.store }

// id reads an id a tool showed.
func (t *toolset) id(s, what string) (int64, error) {
	if id, ok := t.a.s.IDs.Decode(strings.TrimSpace(s)); ok {
		return id, nil
	}
	return 0, fmt.Errorf("no such %s id; use one another tool showed", what)
}

// record runs a write as one action and answers with what it changed.
// What else it spends (an import's titles) is spent with the write, or
// not at all.
func (t *toolset) record(ctx context.Context, tool string, fn func(ctx context.Context) (string, error), also ...spend) (string, error) {
	return t.recordAs(ctx, func(ctx context.Context) (string, string, error) {
		subject, err := fn(ctx)
		return tool, subject, err
	}, also...)
}

// recordAs is record for a write that says itself which tool tells what it
// did (store.RecordAs).
func (t *toolset) recordAs(ctx context.Context, fn func(ctx context.Context) (tool, subject string, err error), also ...spend) (string, error) {
	if err := t.a.budgets.takeAll(t.g.ID, append([]spend{{writesLimit, 1}}, also...)...); err != nil {
		return "", err
	}
	id, err := t.st().RecordAs(ctx, t.g.UserID, t.g.ID, fn)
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
			// What a work the user had gets from its provider isn't undone.
			if !c.Shown() || c.Table == "works" && !e.Added {
				continue
			}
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
// ambiguous title with the candidates.
func (t *toolset) entry(ctx context.Context, rawID, title string) (store.Entry, error) {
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
	if len(same) == 1 {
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

// people finds who the names (or aliases) given are in the library, each
// once. A name that's nobody's is refused: an assistant never makes a
// person, as people have no Undo, so it hands the store IDs, not names.
func (t *toolset) people(ctx context.Context, names []string) ([]int64, error) {
	if len(names) == 0 {
		return nil, nil
	}
	if len(names) > store.MaxPeople {
		return nil, fmt.Errorf("name at most %d people", store.MaxPeople)
	}
	all, err := t.st().People(ctx, t.g.UserID)
	if err != nil {
		return nil, err
	}
	var ids []int64
	var unknown []string
	for _, n := range names {
		who, could := called(all, n)
		if len(could) > 0 {
			return nil, fmt.Errorf("%q could be any of these: %s. Nothing changed. Ask the user which, and call again with a name or alias only they have, "+
				"written so; the user can give them one in Butaca", n, strings.Join(could, "; "))
		}
		if len(who) == 0 {
			unknown = append(unknown, n)
		}
		for _, id := range who {
			if !slices.Contains(ids, id) {
				ids = append(ids, id)
			}
		}
	}
	if len(unknown) == 0 {
		return ids, nil
	}
	msg := "not people in the library: " + strings.Join(unknown, ", ") + "."
	if len(all) > 0 {
		var known []string
		for _, p := range all {
			known = append(known, p.Name)
		}
		msg += " Known: " + strings.Join(known, ", ") + "."
	}
	return nil, errors.New(msg + " Nothing changed. Only the user can add people, in Butaca")
}

// called finds the people with a name or alias: an alias (which can name
// several people) before a name, as the names on a form resolve. When
// none is written so, it's one that differs only in accents, punctuation
// and spaces (titles.Plain). If it could be more than one person's, by
// name, or by spellings of different people, it returns nobody's ID, but
// what each is called.
func called(all []store.PersonSummary, name string) (ids []int64, could []string) {
	is := func(s string) bool { return store.SameName(s, name) }
	for _, p := range all {
		if slices.ContainsFunc(p.Aliases, is) {
			ids = append(ids, p.ID)
		}
	}
	if len(ids) > 0 {
		return ids, nil
	}
	for _, p := range all {
		if !is(p.Name) {
			continue
		}
		ids = append(ids, p.ID)
		if len(p.Aliases) > 0 {
			could = append(could, p.Name+" (also "+strings.Join(p.Aliases, ", ")+")")
		} else {
			could = append(could, p.Name)
		}
	}
	switch len(ids) {
	case 0:
	case 1:
		return ids, nil
	default:
		return nil, could
	}
	plain := titles.Plain(name)
	if plain == "" {
		return nil, nil
	}
	several := false
	var spelled []string // the spellings seen
	for _, p := range all {
		for _, s := range append([]string{p.Name}, p.Aliases...) {
			if titles.Plain(s) != plain || slices.ContainsFunc(spelled, func(o string) bool { return store.SameName(o, s) }) {
				continue
			}
			who, same := called(all, s) // someone's: it's written so
			if len(same) == 0 {
				same = []string{s}
			}
			several = several || len(same) > 1 || len(spelled) > 0 && !slices.Equal(who, ids)
			spelled, could, ids = append(spelled, s), append(could, same...), who
		}
	}
	if several {
		return nil, could
	}
	return ids, nil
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

func (t *toolset) undoAction(ctx context.Context, raw json.RawMessage) (string, error) {
	var args struct {
		ActionID string `json:"action_id"`
	}
	if err := mcp.DecodeArgs(raw, &args); err != nil {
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
