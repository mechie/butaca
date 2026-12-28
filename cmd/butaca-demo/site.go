package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"html/template"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mechie/butaca/internal/demosite"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/web"
)

// buildSite writes the demo site to dir, beside the app already built
// into dir/demo/butaca.wasm: the library and its covers, the app's static
// files, the service worker and the landing page (also the 404 page, so a
// deep link starts the demo and then goes there). The worker reads
// demo/meta.json to tell a saved library of an older schema, and the
// app's size to count its download (the host may send it compressed).
// The worker ends with the app's hash (APP), as meta.json has it: a
// browser updates a worker only when its scripts change, and a release
// may change only the app.
func buildSite(ctx context.Context, dir, src string) error {
	app, err := os.ReadFile(filepath.Join(dir, "demo", "butaca.wasm"))
	if err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(dir, "demo", "demo.db")); err == nil {
		return fmt.Errorf("%s already has a site: start from one with only the app in demo/, as make site does", dir)
	}
	if err := os.MkdirAll(filepath.Join(dir, "demo"), 0o755); err != nil { // #nosec G301 -- a public website's folder
		return err
	}
	schema, err := demosite.Build(ctx, filepath.Join(dir, "demo", "demo.db"), filepath.Join(dir, "covers"), time.Now())
	if err != nil {
		return err
	}
	// A new database is its owner's alone (db.Open); the site's host reads
	// this one.
	if err := os.Chmod(filepath.Join(dir, "demo", "demo.db"), 0o644); err != nil { // #nosec G302 -- a public website's file
		return err
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(app))
	meta, err := json.Marshal(map[string]any{"schema": schema, "bytes": len(app), "app": hash})
	if err != nil {
		return err
	}
	if err := writeFile(filepath.Join(dir, "demo", "meta.json"), meta); err != nil {
		return err
	}
	if err := os.CopyFS(filepath.Join(dir, "static"), web.StaticFS()); err != nil {
		return err
	}
	for name, to := range map[string]string{"sw.js": "sw.js", "fs.js": "demo/fs.js"} {
		b, err := os.ReadFile(filepath.Join(src, name))
		if err != nil {
			return err
		}
		if name == "sw.js" {
			b = fmt.Appendf(b, "const APP = %q;\n", hash)
		}
		if err := writeFile(filepath.Join(dir, to), b); err != nil {
			return err
		}
	}
	if err := writeLanding(dir, src); err != nil {
		return err
	}
	return writeConnect(dir, src)
}

// writeConnect fills in the page stores' sign-ins come back through
// (site/landing/connect/connect.js), one address whatever the language,
// so it holds every language's words.
func writeConnect(dir, src string) error {
	page := filepath.Join("landing", "connect", "index.html")
	tpl, err := template.ParseFiles(filepath.Join(src, page))
	if err != nil {
		return err
	}
	var b bytes.Buffer
	if err := tpl.Execute(&b, []*i18n.Printer{i18n.For("en"), i18n.For("ca")}); err != nil {
		return err
	}
	return writeFile(filepath.Join(dir, page), b.Bytes())
}

// landingPages names each language's landing page; English's is the
// site's index, and its 404 page too.
var landingPages = map[string]string{"en": "/", "ca": "/ca.html"}

// landingNote is one of the pictures the landing page's numbered marks
// show: site/landing/note<N>[-ca][-dark].webp, W×H being the size it's
// shown at.
type landingNote struct {
	N, W, H      int
	Alt, Caption string
}

var landingNotes = []landingNote{
	{1, 450, 256, "site.note1.alt", "site.note1.caption"},
	{2, 400, 190, "site.note2.alt", "site.note2.caption"},
	{3, 450, 216, "site.note3.alt", "site.note3.caption"},
	{4, 450, 349, "site.note4.alt", "site.note4.caption"},
	{5, 848, 600, "site.note5.alt", "site.note5.caption"},
	{6, 840, 299, "site.note6.alt", "site.note6.caption"},
	{7, 840, 287, "site.note7.alt", "site.note7.caption"},
}

// writeLanding writes the landing page in each language, and its pictures,
// font and stylesheet into landing/.
func writeLanding(dir, src string) error {
	if err := os.CopyFS(filepath.Join(dir, "landing"), os.DirFS(filepath.Join(src, "landing"))); err != nil {
		return err
	}
	for lang, page := range landingPages {
		p := i18n.For(lang)
		tpl, err := template.New("index.html").Funcs(template.FuncMap{"t": p.T, "lastWord": lastWord}).ParseFiles(filepath.Join(src, "index.html"))
		if err != nil {
			return err
		}
		other := "ca"
		if lang == "ca" {
			other = "en"
		}
		data := struct {
			Lang     string
			Default  bool
			Other    struct{ Lang, Page string }
			Pages    map[string]string
			Notes    []landingNote
			Pictures string // the pictures' suffix: none for English's
		}{Lang: p.Lang, Default: page == "/", Pages: landingPages, Notes: landingNotes}
		if lang != "en" {
			data.Pictures = "-" + lang
		}
		data.Other.Lang, data.Other.Page = other, landingPages[other]
		names := []string{strings.TrimPrefix(page, "/")}
		if page == "/" {
			names = []string{"index.html", "404.html"}
		}
		for _, name := range names {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			err = tpl.Execute(f, data)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		}
	}
	return nil
}

func writeFile(path string, b []byte) error {
	return os.WriteFile(path, b, 0o644) // #nosec G306 G703 -- a public website's file, in the folder the caller chose
}

// lastWord splits s before its last word, which a note's mark keeps on
// its line.
func lastWord(s string) []string {
	i := strings.LastIndex(s, " ") + 1
	return []string{s[:i], s[i:]}
}
