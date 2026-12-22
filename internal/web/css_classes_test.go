package web

import (
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"testing"
)

// TestCSSClassesAreUsed fails on a class app.css defines that no template,
// Go source or script mentions, nor builds from a prefix (`c-{{.Type}}`).
func TestCSSClassesAreUsed(t *testing.T) {
	t.Parallel()
	css, err := os.ReadFile("static/app.css")
	if err != nil {
		t.Fatal(err)
	}
	comments := regexp.MustCompile(`(?s)/\*.*?\*/`)
	selectors := regexp.MustCompile(`([^{}]+)\{`)
	classRe := regexp.MustCompile(`\.([a-zA-Z_][\w-]*)`)
	classes := map[string]bool{}
	for _, m := range selectors.FindAllStringSubmatch(comments.ReplaceAllString(string(css), ""), -1) {
		if strings.HasPrefix(strings.TrimSpace(m[1]), "@") {
			continue
		}
		for _, c := range classRe.FindAllStringSubmatch(m[1], -1) {
			classes[c[1]] = true
		}
	}

	var files []string
	for _, pattern := range []string{"templates/*.html", "static/*.js", "*.go", "../*/*.go", "../../kit/*/*.go"} {
		matches, err := filepath.Glob(pattern)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, matches...)
	}
	words := map[string]bool{}
	var prefixes []string
	wordRe := regexp.MustCompile(`[\w-]+`)
	prefixRe := regexp.MustCompile("([\\w-]+)(?:\\{\\{|\"\\s*\\+|`\\s*\\+)")
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range wordRe.FindAllString(string(b), -1) {
			words[w] = true
		}
		for _, m := range prefixRe.FindAllStringSubmatch(string(b), -1) {
			prefixes = append(prefixes, m[1])
		}
	}

	built := func(class string) bool {
		for _, p := range prefixes {
			rest, ok := strings.CutPrefix(class, p)
			if !ok || rest == "" {
				continue
			}
			if strings.HasSuffix(p, "-") || strings.Trim(rest, "0123456789") == "" {
				return true
			}
		}
		return false
	}

	var unused []string
	for c := range classes {
		if !words[c] && !built(c) {
			unused = append(unused, c)
		}
	}
	sort.Strings(unused)
	if len(unused) > 0 {
		t.Errorf("classes in app.css used nowhere: %v", unused)
	}
}
