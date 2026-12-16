// Package i18n holds the UI's message catalogs and locale-aware
// formatting. Every user-visible string goes through a Printer by message
// ID; templates hold no hard-coded English.
//
// Messages are fmt formats, so translations can reorder arguments with
// %[n]v. Plurals are two messages, ID.one and ID.other: English and
// Catalan both use "one" for exactly 1.
package i18n

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/fuzzy"
)

// Default is the locale used when nothing else matches. Every other
// catalog must translate every message (TestCatalogs); the fallback to
// Default only matters while a message is being added.
const Default = "en"

var catalogs = map[string]map[string]string{
	"en": en,
	"ca": ca,
}

// Locales lists the supported locales, default first.
func Locales() []string { return []string{"en", "ca"} }

func Supported(lang string) bool { _, ok := catalogs[lang]; return ok }

type langKey struct{}

// WithLang returns ctx carrying the viewer's language, for code below the
// web layer (the store picks localized titles by it).
func WithLang(ctx context.Context, lang string) context.Context {
	return context.WithValue(ctx, langKey{}, lang)
}

// LangFrom returns the language WithLang put in ctx, or Default. The
// result is always one of Locales() (the list's own string, never the
// caller's), so it is safe to build into SQL.
func LangFrom(ctx context.Context) string {
	lang, _ := ctx.Value(langKey{}).(string)
	for _, l := range Locales() {
		if l == lang {
			return l
		}
	}
	return Default
}

// A Printer renders messages, dates and numbers for one locale.
type Printer struct {
	Lang string
	msgs map[string]string
}

// For returns the Printer for lang, or for Default if lang isn't
// supported.
func For(lang string) *Printer {
	if !Supported(lang) {
		lang = Default
	}
	return &Printer{Lang: lang, msgs: catalogs[lang]}
}

func (p *Printer) lookup(id string) (string, bool) {
	if m, ok := p.msgs[id]; ok {
		return m, true
	}
	m, ok := en[id]
	return m, ok
}

// T returns message id formatted with args; a message with no verbs
// (a plural form that spells its number out) is returned as it is. A
// missing ID renders as "[id]" so it is easy to spot (and a test fails
// on it).
func (p *Printer) T(id string, args ...any) string {
	m, ok := p.lookup(id)
	if !ok {
		return "[" + id + "]"
	}
	if len(args) == 0 || !strings.Contains(m, "%") {
		return m
	}
	s := fmt.Sprintf(m, args...)
	if p.Lang == "ca" {
		s = elide(s)
	}
	return s
}

// elidable finds Catalan's el, al and del before 1 or 11, the numbers
// read with a vowel (u, onze), which an argument can put there: "el %s"
// with a date on the 1st, "del %d %%" at 1 %.
var elidable = regexp.MustCompile(`\b([Ee]l|[Aa]l|[Dd]el) (1|11)\b`)

// elide gives them their elided forms: "l'1 de març", "a l'11", "de
// l'1 %". Other numbers, years included, keep el, al and del.
func elide(s string) string {
	if !strings.Contains(s, "l 1") {
		return s
	}
	return elidable.ReplaceAllStringFunc(s, func(m string) string {
		art, n, _ := strings.Cut(m, " ")
		elided := map[string]string{
			"el": "l'", "El": "L'", "al": "a l'", "Al": "A l'", "del": "de l'", "Del": "De l'",
		}[art]
		return elided + n
	})
}

// N returns the plural form of id for n, formatted with n and then args.
func (p *Printer) N(id string, n int, args ...any) string {
	form := ".other"
	if n == 1 {
		form = ".one"
	}
	return p.T(id+form, append([]any{n}, args...)...)
}

// Has reports whether id exists in this locale or the default.
func (p *Printer) Has(id string) bool { _, ok := p.lookup(id); return ok }

// Date renders a fuzzy date at its own precision.
func (p *Printer) Date(d fuzzy.Date) string {
	switch d.Precision() {
	case fuzzy.Year:
		return strconv.Itoa(d.Year())
	case fuzzy.Month:
		return p.T("date.format.month", p.MonthName(d.Month()), d.Year())
	case fuzzy.Day:
		return p.T("date.format.day", p.T(fmt.Sprintf("month.of.%d", d.Month())), d.Year(), d.Day())
	}
	return ""
}

// PassDates says when a pass on a work of type typ was: one date when
// that's all there is (or both are the same), a range, or, with no end,
// when it started.
func (p *Printer) PassDates(typ string, started, finished fuzzy.Date) string {
	if finished == "" {
		if started == "" {
			return ""
		}
		return p.T("pass.started_on", p.Date(started))
	}
	when := p.Date(finished)
	if started != "" && started != finished {
		when = p.T("pass.date_range", p.Date(started), when)
	}
	return p.T("pass.dates."+typ, when)
}

// MonthName returns the short name of month m (1–12).
func (p *Printer) MonthName(m int) string { return p.T(fmt.Sprintf("month.%d", m)) }

// Number renders f with the locale's decimal separator and no trailing
// zeros.
func (p *Printer) Number(f float64) string {
	s := strconv.FormatFloat(f, 'f', -1, 64)
	return strings.Replace(s, ".", p.T("number.decimal"), 1)
}

// ParseNumber reads a number typed with either decimal separator.
func ParseNumber(s string) (float64, error) {
	return strconv.ParseFloat(strings.Replace(strings.TrimSpace(s), ",", ".", 1), 64)
}

// Match picks the best supported locale for an Accept-Language header,
// honouring q-values; "" if none matches.
func Match(acceptLanguage string) string {
	best, bestQ := "", 0.0
	for part := range strings.SplitSeq(acceptLanguage, ",") {
		tag, params, _ := strings.Cut(strings.TrimSpace(part), ";")
		q := 1.0
		if v, ok := strings.CutPrefix(strings.TrimSpace(params), "q="); ok {
			if f, err := strconv.ParseFloat(v, 64); err == nil {
				q = f
			}
		}
		base, _, _ := strings.Cut(strings.ToLower(tag), "-")
		if Supported(base) && q > bestQ {
			best, bestQ = base, q
		}
	}
	return best
}
