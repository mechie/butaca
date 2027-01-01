package web

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/fnv"
	"html/template"
	"io/fs"
	"math"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/mechie/butaca/internal/covers"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/pid"
	"github.com/mechie/butaca/internal/store"
	"github.com/mechie/butaca/kit/markdown"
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

// sharedFuncs are the template functions every request shares; funcsFor adds
// the ones bound to a request.
var sharedFuncs = template.FuncMap{
	"seq":      seq,
	"dict":     dict,
	"inList":   func(v string, list []string) bool { return slices.Contains(list, v) },
	"forTypes": forTypes,
	"fits":     filterFits,
	"typed":    typedText,
	"pct":      pct,
	"scale":    scale,
	"fixed":    fixed,
	"icon":     icon,
	"typeIcon": typeIcon,
	"json":     jsonText,
	"list":     func(v ...string) []string { return v },
	"add":      func(a, b int) int { return a + b },
	"sub":      func(a, b int) int { return a - b },
	"newKey":   rand.Text,
	"hue":      func(id int64) int64 { return id % 8 },
	"shade":    shade,
	"initial": func(name string) string {
		for _, r := range name {
			return strings.ToUpper(string(r))
		}
		return "?"
	},
	"thumb":    covers.Thumb,
	"md":       markdown.Render,
	"maxNotes": func() int { return store.MaxNotes },
}

func mustPages() map[string]*template.Template {
	base := template.Must(template.New("").Funcs(sharedFuncs).Funcs(funcsFor(nil, nil, nil, nil)).ParseFS(templateFS, "templates/layout.html", "templates/partials.html", "templates/art.html"))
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

// funcsFor binds the template functions that need the request's locale
// and the server's codec and covers; photo looks up a person's photo.
func funcsFor(p *i18n.Printer, ids *pid.Codec, cs *covers.Store, photo func(int64) (string, error)) template.FuncMap {
	return template.FuncMap{
		"photo":     photo,
		"pid":       ids.Encode,
		"rateKey":   func(k store.RateKey) string { return rateKey(ids, k) },
		"coverSize": cs.Size,
		"tint":      cs.Tint,
		"t":         p.T,
		"tn":        p.N,
		"date":      p.Date,
		"passDates": p.PassDates,
		"num":       p.Number,
		"players":   func(rarity float64) string { return players(p, rarity) },
		"int":       p.Int,
		"runtime": func(minutes any) string {
			if m, ok := minutes.(int64); ok {
				return runtime(p, int(m))
			}
			return runtime(p, minutes.(int))
		},
		"hours":       func(minutes int) string { return hours(p, minutes) },
		"played":      func(hours float64) string { return runtime(p, int(math.Round(hours*60))) },
		"sitting":     func(r store.BacklogRow) string { return sitting(p, r) },
		"episodes":    func(l store.Length) string { return episodes(p, l) },
		"names":       func(names []string) string { return andList(p, names) },
		"month":       p.MonthName,
		"typ":         func(t string) string { return p.T("type." + t) },
		"status":      func(s string) string { return p.T("status." + s) },
		"serviceName": func(v string) string { return serviceName(p, v) },
		"serviceLogo": serviceLogo,
		"service":     func(v string) template.HTML { return serviceTag(p, v) },
		"format": func(f string) string {
			if knownFormat(f) {
				return p.T("format." + f)
			}
			return f
		},
		"animeFormat": func(f string) string {
			if slices.Contains(animeFormats, f) {
				return p.T("anime.format." + f)
			}
			return strings.ReplaceAll(f, "_", " ")
		},
		"seasonTitle": func(title string) string { return seasonTitle(p, title) },
	}
}

// animeFormats are AniList's formats with a name in each language; the
// others (OVA, ONA) read the same everywhere.
var animeFormats = []string{"TV", "TV_SHORT", "MOVIE", "SPECIAL", "MUSIC"}

// untitledSeason is the name of a season without a title of its own
// (TMDB's, and AniList's through anilist.seasonTitle).
var untitledSeason = regexp.MustCompile(`^Season (\d{1,4})$`)

// seasonTitle is a season's title, in the viewer's language if it has
// none of its own.
func seasonTitle(p *i18n.Printer, title string) string {
	if m := untitledSeason.FindStringSubmatch(title); m != nil {
		n, _ := strconv.Atoi(m[1])
		return p.T("season.untitled", n)
	}
	return title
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
