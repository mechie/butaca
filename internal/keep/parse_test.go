package keep

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

func jsonl(t *testing.T, res Result) []byte {
	t.Helper()
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	for _, l := range res.Lines {
		if err := enc.Encode(l); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range res.Skipped {
		enc.Encode(s)
	}
	return b.Bytes()
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := "testdata/" + name
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s differs; run go test ./internal/keep -update and review the diff\n%s", name, got)
	}
}

func TestParseConcatenated(t *testing.T) {
	f, err := os.Open("testdata/export.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	notes, err := ReadNotes(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(notes) != 5 {
		t.Fatalf("%d notes", len(notes))
	}
	res := Parse(notes)
	golden(t, "export.golden.jsonl", jsonl(t, res))

	// The identity ignores the tilde, case and spacing; true duplicates
	// get a counter.
	refs := map[string]string{}
	for _, l := range res.Lines {
		refs[l.Text] = l.Ref
	}
	if a, b := refs["Northbound (w/ Sam)"], refs["northbound  (W/ Sam)"]; !strings.HasSuffix(a, ":1") || !strings.HasSuffix(b, ":2") || a[:len(a)-2] != b[:len(b)-2] {
		t.Errorf("duplicates: %s %s", a, b)
	}
	if Normalize("~ Iron Garden (ongoing)") != Normalize("iron  garden (Ongoing)") {
		t.Error("tilde or case changes identity")
	}
}

func TestParseDir(t *testing.T) {
	notes, err := ReadDir(os.DirFS("testdata/takeout"))
	if err != nil {
		t.Fatal(err)
	}
	res := Parse(notes)
	golden(t, "takeout.golden.jsonl", jsonl(t, res))
	if len(res.Lines) != 3 || res.Lines[2].Kind != Watch || res.Lines[2].Year != 2025 {
		t.Errorf("lines %+v", res.Lines)
	}
}

func TestReadNotesErrors(t *testing.T) {
	if _, err := ReadNotes(strings.NewReader(`{"title": "x"} {not json`)); err == nil {
		t.Error("bad JSON accepted")
	}
}
