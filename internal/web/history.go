package web

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// A change in an entry's history, told in words: what happened, its
// details, and the change Undo reverses.
type historyLine struct {
	Text    string
	Details []string
	Undo    int64 // the change's ID; 0 when it can't be undone, or a later change undid or rewrote it
}

// What happened at one moment: the changes logged in the same second
// (adding a title writes its entry, work and pass at once).
type historyEvent struct {
	Time  string // the time of day with its zone, as shown
	At    string // RFC 3339, for <time datetime>
	Via   string // the assistant that made these changes; "" for the user
	Lines []historyLine
}

// historyData is an entry's history page.
type historyData struct {
	Entry store.Entry
	Days  []historyDay
}

type historyDay struct {
	Label  string
	Events []historyEvent
}

// fieldKind is how a logged column reads in the history.
type fieldKind int

const (
	fieldHidden fieldKind = iota // bookkeeping: not shown
	fieldText
	fieldScore
	fieldNumber
	fieldDate
	fieldFlag // 0 or 1, or a value or none: history.flag.<table>.<col>.on / .off
	fieldStatus
	fieldType
	fieldFormat
	fieldService
	fieldCompletion
	fieldOutcome
	fieldDetails // a JSON object of passDetails
	fieldReorder // a position in a list: history.field.<table>.<col> when it moves within it
	fieldStamp   // when something was last done: history.flag.<table>.<col>.on when done, .off when cleared
	fieldMove    // a row moved to another (store's moves): the headline is history.<table>.<col>
	fieldGenres  // a JSON list of genre IDs
	fieldPlayers // a JSON list of a play's players (store.PlayFields)
)

// historyFields says how each column of the tables in an entry's history
// reads (store.HistoryTables); a shown one is labelled by
// history.field.<table>.<col>. A row's own ID and when it was made aren't
// logged as changes (store's diff). TestHistoryInWords fails on a
// column missing here, and the route sweep on a change that reads as
// nothing but its headline.
var historyFields = map[string]map[string]fieldKind{
	"library_entries": {
		"in_backlog": fieldFlag, "score": fieldScore, "score_declined": fieldFlag, "notes": fieldText,
		"backlog_rank": fieldReorder, "news_seen_at": fieldStamp, "work_id": fieldMove,
		"source_ref": fieldHidden, "source_order": fieldHidden, "deleted_at": fieldHidden,
		"user_id": fieldHidden, "merged_into": fieldHidden,
	},
	"works": {
		"type": fieldType, "title": fieldText, "original_title": fieldText, "release_date": fieldDate,
		"cover_path": fieldFlag, "is_custom": fieldFlag,
		"sort_index": fieldHidden, "external_ids": fieldHidden, "metadata": fieldHidden, "metadata_at": fieldHidden,
		"titles": fieldHidden, "links": fieldHidden, "links_at": fieldHidden, "deleted_at": fieldHidden,
		"parent_id": fieldHidden, "merged_into": fieldHidden, "created_by": fieldHidden,
		"minutes": fieldHidden, "episodes": fieldHidden, "aired_episodes": fieldHidden, "genres": fieldHidden,
		"custom_genres": fieldGenres,
	},
	"passes": {
		"status": fieldStatus, "ongoing": fieldFlag, "started": fieldDate, "finished": fieldDate,
		"score": fieldScore, "score_declined": fieldFlag, "notes": fieldText, "format": fieldFormat, "service": fieldService, "platform": fieldText,
		"completion": fieldCompletion, "hours": fieldNumber, "progress": fieldText,
		"details": fieldDetails, "is_repeat": fieldFlag, "season_work_id": fieldText, "entry_id": fieldMove,
		"still_on": fieldDate, "stopped_at": fieldHidden, "hours_typed_at": fieldHidden,
		"source_ref": fieldHidden, "source_order": fieldHidden, "deleted_at": fieldHidden,
	},
	"activity": {
		"date": fieldDate, "note": fieldText, "entry_id": fieldMove, "pass_id": fieldMove,
		"source_ref": fieldHidden, "deleted_at": fieldHidden,
	},
	"recommendations": {
		"date": fieldDate, "note": fieldText, "entry_id": fieldMove, "person_id": fieldMove,
		"free_text":  fieldHidden, // the headline's who, when it isn't a person
		"source_ref": fieldHidden, "deleted_at": fieldHidden,
	},
	"plays": {
		"date": fieldDate, "outcome": fieldOutcome, "notes": fieldText, "entry_id": fieldMove,
		"players": fieldPlayers, "winners": fieldPlayers, "my_score": fieldText,
		"source_ref": fieldHidden, "deleted_at": fieldHidden,
	},
	"entry_tags":  {"entry_id": fieldHidden, "tag_id": fieldHidden},
	"entry_owned": {"entry_id": fieldHidden, "service": fieldHidden, "state": fieldHidden, "platform": fieldText},
	"pass_people": {"pass_id": fieldHidden, "person_id": fieldHidden},
}

// passDetails are the keys of passes.details, each labelled by
// history.field.passes.details.<key>.
var passDetails = []string{"venue", "city", "performers"}

// historyDays tells an entry's changes (newest first) by day, in the
// user's time zone, naming the assistant of those an action made.
func historyDays(p *i18n.Printer, now time.Time, changes []store.Change, actions []store.ActionBy) []historyDay {
	via := func(c store.Change) string {
		for _, a := range actions {
			if c.ID >= a.First && c.ID <= a.Last {
				return a.Name
			}
		}
		return ""
	}
	var days []historyDay
	for i, c := range changes {
		at, err := time.Parse(time.RFC3339, c.At)
		if err != nil {
			continue
		}
		at = at.In(now.Location())
		label := dayLabel(p, now, at)
		if len(days) == 0 || days[len(days)-1].Label != label {
			days = append(days, historyDay{Label: label})
		}
		d := &days[len(days)-1]
		by := via(c)
		if len(d.Events) == 0 || changes[i-1].At != c.At || d.Events[len(d.Events)-1].Via != by {
			d.Events = append(d.Events, historyEvent{Time: at.Format("15:04 MST"), At: at.Format(time.RFC3339), Via: by})
		}
		e := &d.Events[len(d.Events)-1]
		e.Lines = append(e.Lines, describeChange(p, c))
	}
	return days
}

func dayLabel(p *i18n.Printer, now, at time.Time) string {
	y1, m1, d1 := now.Date()
	y2, m2, d2 := at.Date()
	today := time.Date(y1, m1, d1, 0, 0, 0, 0, time.UTC)
	day := time.Date(y2, m2, d2, 0, 0, 0, 0, time.UTC)
	switch today.Sub(day) {
	case 0:
		return p.T("history.today")
	case 24 * time.Hour:
		return p.T("history.yesterday")
	}
	return p.Date(fuzzy.DayOf(at))
}

// describeChange tells one change: a headline by table and operation
// (a new pass by its status), and the fields it set or changed.
func describeChange(p *i18n.Printer, c store.Change) historyLine {
	id := "history." + c.Table + "." + c.Op
	if c.Table == "passes" && c.Op == "insert" {
		id += "." + field(c, "status").After
	}
	who := c.Label
	if c.Table == "entry_owned" {
		state := field(c, "state")
		id += "." + state.After + state.Before
		who = serviceName(p, who)
	}
	if who == "" && c.Table == "recommendations" {
		who = field(c, "free_text").After + field(c, "free_text").Before
	}
	args := []any{who}
	if c.Table == "plays" && c.Op == "update" && c.Label != "" && field(c, "date") == (store.FieldChange{}) { // else its Date line says which
		id, args = "history.plays.update_of", []any{fieldValue(p, fieldDate, c.Label)}
	}
	for _, f := range c.Fields {
		if historyFields[c.Table][f.Field] == fieldMove {
			id, args = "history."+c.Table+"."+f.Field, []any{f.Before, f.After, who}
			break
		}
	}
	l := historyLine{Text: p.T(id, args...)}
	if c.Undoable && !c.Superseded {
		l.Undo = c.ID
	}
	if c.Op != "insert" && c.Op != "update" {
		return l
	}
	fields := slices.Clone(c.Fields)
	slices.SortStableFunc(fields, func(a, b store.FieldChange) int { return fieldRank(a.Field) - fieldRank(b.Field) })
	for _, f := range fields {
		kind := historyFields[c.Table][f.Field]
		if c.Op == "insert" && (kind == fieldStatus && c.Table == "passes" || kind == fieldFlag && !flagOn(f.After)) {
			continue
		}
		l.Details = append(l.Details, describeField(p, c.Table, kind, f)...)
	}
	return l
}

// fieldOrder is the order a change's details read in, as on its form;
// the rest (flags, mostly) follow.
var fieldOrder = []string{"season_work_id", "status", "type", "title", "original_title", "release_date", "custom_genres", "started", "finished", "date",
	"score", "score_declined", "format", "completion", "service", "platform", "hours", "progress", "details", "outcome", "players", "winners", "my_score", "note", "notes"}

func fieldRank(name string) int {
	if i := slices.Index(fieldOrder, name); i >= 0 {
		return i
	}
	return len(fieldOrder)
}

func field(c store.Change, name string) store.FieldChange {
	i := slices.IndexFunc(c.Fields, func(f store.FieldChange) bool { return f.Field == name })
	if i < 0 {
		return store.FieldChange{}
	}
	return c.Fields[i]
}

func flagOn(v string) bool { return v != "" && v != "0" }

func describeField(p *i18n.Printer, table string, kind fieldKind, f store.FieldChange) []string {
	switch kind {
	case fieldHidden, fieldMove:
		return nil
	case fieldReorder:
		if f.Before == "" || f.After == "" {
			return nil // joined or left the list: in_backlog says so
		}
		return []string{p.T("history.field." + table + "." + f.Field)}
	case fieldStamp:
		switch {
		case f.After == f.Before:
			return nil
		case f.After == "":
			return []string{p.T("history.flag." + table + "." + f.Field + ".off")}
		}
		return []string{p.T("history.flag." + table + "." + f.Field + ".on")}
	case fieldFlag:
		if flagOn(f.After) == flagOn(f.Before) {
			return nil
		}
		state := "off"
		if flagOn(f.After) {
			state = "on"
		}
		return []string{p.T("history.flag." + table + "." + f.Field + "." + state)}
	case fieldDetails:
		var before, after map[string]string
		json.Unmarshal([]byte(f.Before), &before)
		json.Unmarshal([]byte(f.After), &after)
		var out []string
		for _, k := range passDetails {
			out = append(out, setOrChange(p, p.T("history.field.passes.details."+k), before[k], after[k])...)
		}
		return out
	}
	if f.Field == "season_work_id" && f.Before == f.After && f.After != "" { // another show's of the same name
		return []string{p.T("history.set", p.T("history.field."+table+"."+f.Field), f.After)}
	}
	show := func(v string) string { return fieldValue(p, kind, v) }
	return setOrChange(p, p.T("history.field."+table+"."+f.Field), show(f.Before), show(f.After))
}

func setOrChange(p *i18n.Printer, label, before, after string) []string {
	switch {
	case before == after:
		return nil
	case before == "":
		return []string{p.T("history.set", label, after)}
	case after == "":
		return []string{p.T("history.cleared", label)}
	}
	return []string{p.T("history.change", label, before, after)}
}

// fieldValue shows a logged value the way the rest of the app does.
func fieldValue(p *i18n.Printer, kind fieldKind, v string) string {
	if v == "" {
		return ""
	}
	switch kind {
	case fieldScore, fieldNumber:
		if n, err := strconv.ParseFloat(v, 64); err == nil {
			return p.Number(n)
		}
	case fieldDate:
		if d, err := fuzzy.Parse(v); err == nil {
			return p.Date(d)
		}
	case fieldStatus:
		return p.T("status." + v)
	case fieldType:
		return p.T("type." + v)
	case fieldFormat:
		if knownFormat(v) {
			return p.T("format." + v)
		}
	case fieldService:
		return serviceName(p, v)
	case fieldCompletion:
		return p.T("completion." + v)
	case fieldOutcome:
		return p.T("outcome." + v)
	case fieldGenres:
		var ids []string
		if json.Unmarshal([]byte(v), &ids) == nil {
			names := make([]string, 0, len(ids))
			for _, g := range genreLinks(p, ids) {
				names = append(names, g.Name)
			}
			return strings.Join(names, ", ")
		}
	case fieldPlayers:
		var names []string
		if json.Unmarshal([]byte(v), &names) == nil {
			// A name that could read as several, or as one in quotes, goes in
			// quotes, with its own closing ones doubled.
			opens, closes, _ := strings.Cut(p.T("history.name_quoted", "|"), "|")
			for i, n := range names {
				switch {
				case n == "":
					names[i] = p.T("plays.me")
				case strings.Contains(n, ",") || strings.HasPrefix(n, opens):
					names[i] = p.T("history.name_quoted", strings.ReplaceAll(n, closes, closes+closes))
				}
			}
			return strings.Join(names, ", ")
		}
	case fieldText:
		if r := []rune(v); len(r) > 80 {
			return string(r[:79]) + "…"
		}
	}
	return v
}

func (s *server) entryHistory(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	if !ok {
		s.notFound(w, r)
		return
	}
	e, err := s.store.Entry(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	days, err := s.historyOf(r, id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	s.render(w, r, http.StatusOK, "history", "", "history.title", historyData{Entry: e, Days: days})
}

// historyOf is an entry's history told by day.
func (s *server) historyOf(r *http.Request, entryID int64) ([]historyDay, error) {
	ctx, u := r.Context(), userID(r)
	changes, err := s.store.History(ctx, u, entryID)
	if err != nil || len(changes) == 0 {
		return nil, err
	}
	actions, err := s.store.ActionsBetween(ctx, u, changes[len(changes)-1].ID, changes[0].ID)
	if err != nil {
		return nil, err
	}
	return historyDays(reqCtx(ctx).printer, s.today(r), changes, actions), nil
}

func (s *server) undoConfirm(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	change, ok2 := s.pathID(r, "change")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	changes, err := s.store.History(r.Context(), userID(r), id)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	i := slices.IndexFunc(changes, func(c store.Change) bool { return c.ID == change && c.Undoable })
	if i < 0 {
		s.notFound(w, r)
		return
	}
	c, pr := changes[i], reqCtx(r.Context()).printer
	s.render(w, r, http.StatusOK, "confirm", "", "confirm.title", confirmData{
		Message: "confirm.undo", Label: describeChange(pr, c).Text,
		Action: r.URL.Path, Back: s.entryURL(id) + "/history",
		Button: "history.undo",
	})
}

func (s *server) undo(w http.ResponseWriter, r *http.Request) {
	id, ok := s.pathID(r, "id")
	change, ok2 := s.pathID(r, "change")
	if !ok || !ok2 {
		s.notFound(w, r)
		return
	}
	if err := s.store.UndoChange(r.Context(), userID(r), id, change); err != nil {
		s.undoFailed(w, r, id, err)
		return
	}
	seeOther(w, r, s.entryURL(id)+"/history")
}

// undoFailed shows the entry's history with why an undo was refused.
func (s *server) undoFailed(w http.ResponseWriter, r *http.Request, id int64, err error) {
	e, eerr := s.store.Entry(r.Context(), userID(r), id)
	days, herr := s.historyOf(r, id)
	if eerr != nil || herr != nil {
		s.fail(w, r, err)
		return
	}
	s.formError(w, r, err, "history", &page{Title: "history.title", Data: historyData{Entry: e, Days: days}})
}
