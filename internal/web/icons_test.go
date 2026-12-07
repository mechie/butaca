package web

import (
	"regexp"
	"testing"
)

// app.js draws a few of the icons itself; they must stay icons.go's.
func TestAppJSIcons(t *testing.T) {
	js, err := staticFS.ReadFile("static/app.js")
	if err != nil {
		t.Fatal(err)
	}
	table := regexp.MustCompile(`var paths = \{([^}]*)\}`).FindSubmatch(js)
	if table == nil {
		t.Fatal("no paths table in app.js")
	}
	entries := regexp.MustCompile(`(\w+): "([^"]*)"`).FindAllSubmatch(table[1], -1)
	if len(entries) == 0 {
		t.Fatal("app.js's paths table is empty")
	}
	for _, m := range entries {
		if name, d := string(m[1]), string(m[2]); icons[name] != d {
			t.Errorf("app.js draws %s as %q, icons.go as %q", name, d, icons[name])
		}
	}
}
