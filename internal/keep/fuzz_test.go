package keep

import (
	"bytes"
	"os"
	"testing"
)

// The import and its reconciliation account for every line by its Ref,
// so a Keep export, whatever it holds, must give each line its own.
func FuzzReadAndParse(f *testing.F) {
	if b, err := os.ReadFile("testdata/export.json"); err == nil {
		f.Add(b)
	}
	f.Add([]byte(`{"title":"Watched 2024","textContent":"Northbound\nnorthbound\n~ Northbound "}`))
	f.Add([]byte(`{"title":"Read 2023","listContent":[{"text":"A","isChecked":true},{"text":"a"}]}{"title":"Read 2023","textContent":"A"}`))
	f.Fuzz(func(t *testing.T, b []byte) {
		notes, err := ReadNotes(bytes.NewReader(b))
		if err != nil {
			return
		}
		res := Parse(notes)
		refs := map[string]int{}
		for i, l := range res.Lines {
			if j, dup := refs[l.Ref]; dup {
				t.Fatalf("lines %d and %d share %s: %q, %q", j, i, l.Ref, res.Lines[j].Text, l.Text)
			}
			refs[l.Ref] = i
		}
	})
}
