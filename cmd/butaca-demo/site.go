package main

import (
	"context"
	"encoding/json"
	"html/template"
	"os"
	"path/filepath"
	"time"

	"github.com/mechie/butaca/internal/demosite"
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/web"
)

// buildSite writes the demo site to dir: the library and its covers, the
// app's static files, the service worker and the landing page (also the
// 404 page, so a deep link starts the demo and then goes there). The
// worker reads demo/meta.json to tell a saved library of an older schema.
func buildSite(ctx context.Context, dir, src string) error {
	if err := os.MkdirAll(filepath.Join(dir, "demo"), 0o755); err != nil { // #nosec G301 -- a public website's folder
		return err
	}
	schema, err := demosite.Build(ctx, filepath.Join(dir, "demo", "demo.db"), filepath.Join(dir, "covers"), time.Now())
	if err != nil {
		return err
	}
	meta, err := json.Marshal(map[string]int{"schema": schema})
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
		if err := writeFile(filepath.Join(dir, to), b); err != nil {
			return err
		}
	}
	return writeLanding(dir, src)
}

func writeLanding(dir, src string) error {
	p := i18n.For("en")
	tpl, err := template.New("index.html").Funcs(template.FuncMap{"t": p.T}).ParseFiles(filepath.Join(src, "index.html"))
	if err != nil {
		return err
	}
	for _, name := range []string{"index.html", "404.html"} {
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		err = tpl.Execute(f, struct{ Lang string }{p.Lang})
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func writeFile(path string, b []byte) error {
	return os.WriteFile(path, b, 0o644) // #nosec G306 G703 -- a public website's file, in the folder the caller chose
}
