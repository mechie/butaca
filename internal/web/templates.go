package web

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"html/template"
	"io/fs"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/fuzzy"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/markdown"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
)

// assetVersion changes whenever a static file does, so browsers that
// cached the old one (for a day; see cacheStatic) fetch the new one.
var assetVersion = hashStatic()

func hashStatic() string {
	h := sha256.New()
	fs.WalkDir(staticFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			b, _ := fs.ReadFile(staticFS, p)
			h.Write([]byte(p))
			h.Write(b)
		}
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Each page template is parsed together with the layout and the shared
// partials into its own set, so every page can define "content".
var pages = mustPages()

// funcStubs lets templates parse; the real, locale-bound functions are
// installed per request in render.
var funcStubs = template.FuncMap{
	"t":         func(string, ...any) string { return "" },
	"tn":        func(string, int, ...any) string { return "" },
	"date":      func(fuzzy.Date) string { return "" },
	"passDates": func(string, fuzzy.Date, fuzzy.Date) string { return "" },
	"num":       func(float64) string { return "" },
	"names":     func([]string) string { return "" },
	"month":     func(int) string { return "" },
	"typ":       func(string) string { return "" },
	"status":    func(string) string { return "" },
	"format":    func(string) string { return "" },
	"seq":       seq,
	"dict":      dict,
	"inList":    func(v string, list []string) bool { return slices.Contains(list, v) },
	"forTypes":  forTypes,
	"fits":      filterFits,
	"pct":       pct,
	"scale":     scale,
	"fixed":     fixed,
	"pid":       func(int64) string { return "" },
	"icon":      icon,
	"typeIcon":  typeIcon,
	"json":      jsonText,
	"list":      func(v ...string) []string { return v },
	"add":       func(a, b int) int { return a + b },
	"sub":       func(a, b int) int { return a - b },
	"hue":       func(id int64) int64 { return id % 8 },
	"shade":     shade,
	"initial": func(name string) string {
		for _, r := range name {
			return strings.ToUpper(string(r))
		}
		return "?"
	},
	"rateKey":   func(store.RateKey) string { return "" },
	"thumb":     covers.Thumb,
	"coverSize": func(string) *covers.Size { return nil },
	"tint":      func(string) string { return "" },
	"photo":     func(int64) string { return "" },
	"md":        markdown.Render,
	"maxNotes":  func() int { return store.MaxNotes },
}

func mustPages() map[string]*template.Template {
	base := template.Must(template.New("").Funcs(funcStubs).ParseFS(templateFS, "templates/layout.html", "templates/partials.html", "templates/art.html"))
	names, err := fs.Glob(templateFS, "templates/*.html")
	if err != nil {
		panic(err)
	}
	out := map[string]*template.Template{}
	for _, n := range names {
		name := path.Base(n)
		if name == "layout.html" || name == "partials.html" || name == "art.html" {
			continue
		}
		out[strings.TrimSuffix(name, ".html")] = template.Must(template.Must(base.Clone()).ParseFS(templateFS, n))
	}
	return out
}

func funcsFor(p *i18n.Printer, ids *pid.Codec, cs *covers.Store) template.FuncMap {
	return template.FuncMap{
		"pid":       ids.Encode,
		"rateKey":   func(k store.RateKey) string { return rateKey(ids, k) },
		"coverSize": cs.Size,
		"tint":      cs.Tint,
		"t":         p.T,
		"tn":        p.N,
		"date":      p.Date,
		"passDates": p.PassDates,
		"num":       p.Number,
		"names":     func(names []string) string { return andList(p, names) },
		"month":     p.MonthName,
		"typ":       func(t string) string { return p.T("type." + t) },
		"status":    func(s string) string { return p.T("status." + s) },
		"format": func(f string) string {
			if knownFormat(f) {
				return p.T("format." + f)
			}
			return f
		},
	}
}

// jsonText writes v as JSON, for a data attribute app.js reads.
func jsonText(v any) (string, error) {
	b, err := json.Marshal(v)
	return string(b), err
}

// pct is part/whole as a whole percentage, 0 when whole is 0.
func pct(part, whole int) int {
	if whole == 0 {
		return 0
	}
	return (200*part + whole) / (2 * whole) // rounded half up
}

// scale is n as a share of most, in an SVG bar's 0–100 viewBox units.
// Anything above zero stays visible.
func scale(n, most int) string {
	if n <= 0 || most <= 0 {
		return "0"
	}
	return fixed(max(1, 100*float64(n)/float64(most)))
}

// fixed writes a number for an SVG attribute: a dot, two decimals at
// most, whatever the locale.
func fixed(f float64) string {
	return strconv.FormatFloat(math.Round(f*100)/100, 'f', -1, 64)
}

func seq(from, to int) []int {
	var out []int
	for i := from; i <= to; i++ {
		out = append(out, i)
	}
	return out
}

func dict(kv ...any) (map[string]any, error) {
	if len(kv)%2 != 0 {
		return nil, errors.New("dict: odd number of arguments")
	}
	m := map[string]any{}
	for i := 0; i < len(kv); i += 2 {
		k, ok := kv[i].(string)
		if !ok {
			return nil, errors.New("dict: key is not a string")
		}
		m[k] = kv[i+1]
	}
	return m, nil
}

// shade picks one of a ticket's five shades for a title, the same one
// each time, so titles without covers side by side look apart.
func shade(title string) uint32 {
	h := fnv.New32a()
	h.Write([]byte(title))
	return h.Sum32() % 5
}
