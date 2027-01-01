package provider

import (
	"context"
	"encoding/json"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/mechie/butaca/internal/fuzzy"
)

// A Source finds works in one provider's catalog.
type Source interface {
	// ID names the source in URLs and external_ids, e.g. "tmdb".
	ID() string
	// Types lists the work types it can search.
	Types() []string
	// Search returns candidates for a typed title.
	Search(ctx context.Context, typ, query string) ([]Candidate, error)
	// Fetch returns one work in full, by the ID a Candidate carried.
	Fetch(ctx context.Context, typ, id string) (*Work, error)
	Health
}

// Health is anything that calls a provider through a Client: it can
// tell whether the provider is being given a rest.
type Health interface {
	Status() Status
}

// Candidate is a search hit, enough to pick the right one.
type Candidate struct {
	Source        string
	ID            string // the source's ID, as text
	Type          string // the work type
	Title         string
	OriginalTitle string
	ReleaseDate   fuzzy.Date
	CoverURL      string
	Overview      string
	Hint          string   // a short disambiguation, e.g. an author
	Format        string   // AniList's format (TV, MOVIE…), which pages translate
	Episodes      int      // an anime show's episode count; 0: unknown
	FeedURLs      []string // a podcast's feed, at the URLs the source knows it by
	// URL is the work's page at the source, set only where the ID alone
	// can't make one (a page addressed by a slug).
	URL string
}

// Work is a fetched work, normalized.
type Work struct {
	Candidate
	// ExternalIDs is what goes into works.external_ids: the source's own
	// ID plus any others it reports (e.g. IMDb, a TMDB link from AniList).
	ExternalIDs map[string]any
	Seasons     []Season
	// Raw is the provider's response, stored in works.metadata.
	Raw json.RawMessage
	// Titles are the work's titles in other languages, by locale ("ca"),
	// each only if it differs from Title: works.titles. Empty means
	// fetched, none different; nil means not fetched (the source has none,
	// or that request failed), so stored titles are left as they are.
	Titles map[string]string
}

// TitleIn is the work's title for a viewer in lang: Titles[lang], else
// Title.
func (w *Work) TitleIn(lang string) string {
	if t := w.Titles[lang]; t != "" {
		return t
	}
	return w.Title
}

// OtherTitlesIn are the titles shown under TitleIn, muted: Title, then
// OriginalTitle, each only when it isn't already shown.
func (w *Work) OtherTitlesIn(lang string) []string {
	seen := []string{w.TitleIn(lang)}
	for _, t := range []string{w.Title, w.OriginalTitle} {
		if t != "" && !slices.Contains(seen, t) {
			seen = append(seen, t)
		}
	}
	return seen[1:]
}

type langKey struct{}

// WithLang asks a source's searches for results in lang (a UI locale,
// e.g. "ca"), where it has them. Only searches the viewer reads go
// through it: the add page's. Fetches ignore it: a fetch is the
// canonical record, with its other titles in Work.Titles.
func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, langKey{}, lang)
}

// A Localizer is a Source whose Search can answer in other languages
// (with WithLang), not only in the one its catalog is kept in.
type Localizer interface {
	SearchesIn(lang string) bool
}

// LangFrom returns the language WithLang set, or "".
func LangFrom(ctx context.Context) string {
	lang, _ := ctx.Value(langKey{}).(string)
	return lang
}

// Season is one season of a show.
type Season struct {
	Number      int
	Title       string
	ReleaseDate fuzzy.Date
	CoverURL    string
	ExternalIDs map[string]any
}

// Date turns a provider's date ("2024-03-08", "2024", "") into a fuzzy
// date, dropping anything invalid.
func Date(s string) fuzzy.Date {
	if len(s) > 10 {
		s = s[:10]
	}
	d, err := fuzzy.Parse(s)
	if err != nil {
		return ""
	}
	return d
}

// DateOrYear is Date from a provider that writes a year it knows no day
// of as its 1 January: that day comes back as the year alone.
func DateOrYear(s string) fuzzy.Date {
	d := Date(s)
	if year, ok := strings.CutSuffix(string(d), "-01-01"); ok {
		return fuzzy.Date(year)
	}
	return d
}

// emailPattern is an email address. Its end runs on over any further
// "@", so that "a@b.c@d.e" goes whole rather than leaving "a@b.c".
const emailPattern = `[^@` + notInEmail + `]+@[^@` + notInEmail + `]+\.[^` + notInEmail + `]+`

const notInEmail = spaces + `()\[\]{}<>,;:"'`

var (
	email          = regexp.MustCompile(emailPattern)
	bracketedEmail = regexp.MustCompile(`[` + spaces + `]*[(\[{<][^)\]}>]*` + emailPattern + `[^)\]}>]*[)\]}>]`)
	bareEmail      = regexp.MustCompile(strings.ReplaceAll(`(?i)\s*[-–—:|·,]?\s*(?:private\s+feed\s+)?(?:for\s+)?`, `\s`, `[`+spaces+`]`) + emailPattern)
)

// HasEmail reports whether s holds an email address.
func HasEmail(s string) bool { return email.MatchString(s) }

// ScrubEmail takes email addresses out of text bound for a provider,
// along with the "(private feed for ...)" around them, and reports
// whether there were any.
func ScrubEmail(s string) (string, bool) {
	out := bareEmail.ReplaceAllString(bracketedEmail.ReplaceAllString(s, ""), "")
	if out == s {
		return s, false
	}
	// What separated the address from the title goes with it.
	return strings.TrimFunc(out, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune("-–—:|·,", r) }), true
}
