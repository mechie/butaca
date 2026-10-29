// Package keep holds the Keep migration's steps that need no database:
// reading a Google Keep export (Takeout) of yearly lists into Lines with
// a stable identity (this file), checking the offline extraction's
// records against them (extract.go), and assembling those records into
// a plan of works, passes and plays (plan.go). The parser doesn't
// interpret the text: what a line means (titles, companions, seasons) is
// decided by extraction.
package keep

import (
	"crypto/sha1" // #nosec G505 -- an identity hash, not a security one
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// List kinds, from the note title.
const (
	Watch     = "watch"
	Read      = "read"
	Games     = "games"
	BoardGame = "boardgame"
)

// titles maps a yearly list's title to its kind; the year is in brackets.
var titles = regexp.MustCompile(`(?i)^\s*(watch\s*list|read\s*list|game\s*list|board\s*game\s*log)\s*\(\s*(\d{4})\s*\)\s*$`)

func kindOf(word string) string {
	w := strings.ToLower(strings.Join(strings.Fields(word), ""))
	switch w {
	case "watchlist":
		return Watch
	case "readlist":
		return Read
	case "gamelist":
		return Games
	case "boardgamelog":
		return BoardGame
	}
	return ""
}

// Note is one Keep note as Takeout writes it.
type Note struct {
	Title       string `json:"title"`
	TextContent string `json:"textContent"`
	ListContent []struct {
		Text      string `json:"text"`
		IsChecked bool   `json:"isChecked"`
	} `json:"listContent"`
	IsTrashed   bool   `json:"isTrashed"`
	IsArchived  bool   `json:"isArchived"`
	CreatedUsec int64  `json:"createdTimestampUsec"`
	EditedUsec  int64  `json:"userEditedTimestampUsec"`
	FileName    string `json:"-"` // for a directory export
}

// Line is one line of a yearly list, with its provenance.
type Line struct {
	// Ref identifies the line across re-exports:
	// keep:<kind>:<year>:<hash of the normalised text>:<n>, where n counts
	// identical lines in the same note. Line positions aren't used: live
	// lists keep moving.
	Ref         string `json:"ref"`
	Kind        string `json:"kind"`
	Year        int    `json:"year"`
	Note        string `json:"note"`         // the note's title
	NoteCreated string `json:"note_created"` // UTC
	Index       int    `json:"index"`        // position in the note, from 0; checked items come last, roughly in the order they were ticked
	Text        string `json:"text"`         // as written
	Checked     bool   `json:"checked"`      // always false for plain-text notes
	Tilde       bool   `json:"tilde"`        // starts with "~": in progress
}

// Skipped is a note that isn't a yearly list, or a line that is empty.
type Skipped struct {
	Note   string `json:"note"`
	Index  int    `json:"index"` // -1 for a whole note
	Reason string `json:"reason"`
}

// Result is a parsed export.
type Result struct {
	Lines   []Line
	Skipped []Skipped
}

// ReadNotes reads notes from r: either one note, or several JSON objects
// one after another (Takeout's per-note files concatenated).
func ReadNotes(r io.Reader) ([]Note, error) {
	dec := json.NewDecoder(r)
	var notes []Note
	for {
		var n Note
		err := dec.Decode(&n)
		if errors.Is(err, io.EOF) {
			return notes, nil
		}
		if err != nil {
			return nil, fmt.Errorf("note %d: %w", len(notes)+1, err)
		}
		notes = append(notes, n)
	}
}

// ReadDir reads every .json note in a Takeout Keep folder.
func ReadDir(fsys fs.FS) ([]Note, error) {
	names, err := fs.Glob(fsys, "*.json")
	if err != nil {
		return nil, err
	}
	sort.Strings(names)
	var notes []Note
	for _, name := range names {
		f, err := fsys.Open(name)
		if err != nil {
			return nil, err
		}
		ns, err := ReadNotes(f)
		f.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		notes = append(notes, ns...)
	}
	return notes, nil
}

// Parse turns notes into lines. Trashed notes and notes that aren't
// yearly lists are skipped (and reported).
func Parse(notes []Note) Result {
	var res Result
	for _, n := range notes {
		m := titles.FindStringSubmatch(n.Title)
		switch {
		case n.IsTrashed:
			res.Skipped = append(res.Skipped, Skipped{Note: n.Title, Index: -1, Reason: "trashed"})
			continue
		case m == nil:
			res.Skipped = append(res.Skipped, Skipped{Note: n.Title, Index: -1, Reason: "not a yearly list"})
			continue
		}
		kind := kindOf(m[1])
		year, _ := strconv.Atoi(m[2])
		created := time.UnixMicro(n.CreatedUsec).UTC().Format(time.RFC3339)
		type raw struct {
			text    string
			checked bool
		}
		var items []raw
		if len(n.ListContent) > 0 {
			for _, it := range n.ListContent {
				items = append(items, raw{it.Text, it.IsChecked})
			}
		} else {
			for l := range strings.SplitSeq(strings.ReplaceAll(n.TextContent, "\r\n", "\n"), "\n") {
				items = append(items, raw{text: l})
			}
		}
		seen := map[string]int{}
		for i, it := range items {
			norm := Normalize(it.text)
			if norm == "" {
				res.Skipped = append(res.Skipped, Skipped{Note: n.Title, Index: i, Reason: "empty"})
				continue
			}
			seen[norm]++
			res.Lines = append(res.Lines, Line{
				Ref:  fmt.Sprintf("keep:%s:%d:%s:%d", kind, year, hash(norm), seen[norm]),
				Kind: kind, Year: year, Note: n.Title, NoteCreated: created, Index: i,
				Text: it.text, Checked: it.checked, Tilde: strings.HasPrefix(strings.TrimSpace(it.text), "~"),
			})
		}
	}
	return res
}

// Normalize is the text a line's identity is computed from: without the
// in-progress "~" (which comes and goes as a list is used), case, and
// differences in spacing.
func Normalize(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimLeftFunc(strings.TrimPrefix(s, "~"), unicode.IsSpace)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

func hash(s string) string {
	sum := sha1.Sum([]byte(s)) // #nosec G401 -- see the import
	return hex.EncodeToString(sum[:])[:12]
}
