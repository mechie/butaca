// Package i18ntest gives other packages' tests what the i18n package
// keeps to itself.
package i18ntest

import (
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"sync"
)

// IDs returns every message ID in the English catalog, read from its
// source in the module the test runs in.
var IDs = sync.OnceValues(func() ([]string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			break
		}
		up := filepath.Dir(dir)
		if up == dir {
			return nil, errors.New("i18ntest: no go.mod above the working directory")
		}
		dir = up
	}
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, "internal", "i18n", "en.go"), nil, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	var ids []string
	ast.Inspect(f, func(n ast.Node) bool {
		if kv, ok := n.(*ast.KeyValueExpr); ok {
			if lit, ok := kv.Key.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if id, err := strconv.Unquote(lit.Value); err == nil {
					ids = append(ids, id)
				}
			}
		}
		return true
	})
	return ids, nil
})
