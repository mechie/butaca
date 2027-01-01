package titles

import (
	"slices"
	"testing"
	"unicode"
	"unicode/utf8"

	"golang.org/x/text/unicode/norm"
)

func TestFold(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"The Long Orbit":            "long orbit",
		"Salt & Static":             "salt and static",
		"Nöel's Café: Part II":      "noels cafe part 2",
		"L'Hivern":                  "hivern",
		"L’Ombra del Vent":          "ombra del vent",
		"L'":                        "l",
		"L'!":                       "l",
		"  A  ":                     "a",
		"Els Dies Grisos (Edició)":  "dies grisos edicio",
		"Lighthouse—Keeper's Diary": "lighthouse keepers diary",
		"Cel·la  Única!":            "cella unica",
		"Ōkami: Remastered":         "okami remastered",
		"Don't Starve":              "dont starve",
		"Les Misérables (2012)":     "miserables 2012",
		"Una Nit Llarga":            "nit llarga",
		"Der Lange Weg":             "der lange weg",
		"Die Hard":                  "die hard",
		"Final Fantasy XIV":         "final fantasy 14",
		"Ştiinţă și Ąźł":            "stiinta si azl",
		"Straße Ærø Œuvre":          "strasse aero oeuvre",
		"Chapter IV, Part VI":       "chapter 4 part 6",
		"Poke\u0301mon Cafe\u0301":  "pokemon cafe", // decomposed accents
		"I, V and X":                "i v and x",
		"Hà Nội":                    "ha noi",
		"Ha\u0300 No\u0323\u0302i":  "ha noi", // the same, decomposed
		"Nǐ Hǎo":                    "ni hao",
		"Ni\u030c Ha\u030co":        "ni hao",
		"İstanbul":                  "istanbul",
		"λόγος\u0387μῦθος":          "λόγος μῦθος",
		"λόγος`μῦθος":               "λόγος μῦθος",
		"Д’Артаньян":                "дартаньян",
		"Ōé":                        "oe",
	} {
		if got := Fold(in); got != want {
			t.Errorf("Fold(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPlain(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"The Long Orbit":        "the long orbit",
		"Final Fantasy VII":     "final fantasy vii",
		"L'Hivern & Cel·la!":    "lhivern and cella",
		"Les Misérables (2012)": "les miserables 2012",
		"Ce\u0301l·la":          "cella", // a decomposed accent before the dot
		"का·ख":                  "का ख",  // the dot after a mark on a letter that isn't Latin
	} {
		if got := Plain(in); got != want {
			t.Errorf("Plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearch(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		title string
		in    []string
		out   []string
	}{
		{"Història d'una Ànima",
			[]string{"anima", "ànima", "ÀNIMA", "historia", "HISTÒRIA", "d’una", "d'una", "duna", "a\u0300nima", "anima historia", "his  ima", " anima\t", "", " "},
			[]string{"animal", "anima historias", "animahistoria", "d uma"}},
		{"The Lighthouse Keeper’s Diary",
			[]string{"keeper lighthouse", "diary the", "keeper's", "house", "lighthouse, keeper", "diary!", "- diary -"},
			[]string{"keeper lighthouses", "light!", "keeper, ferry"}},
		{"X-Men", []string{"x-men", "x men", "men x", "-men", "x-"}, []string{"xmen"}},
		{"Next Women", []string{"x men"}, []string{"x-men", "-men", "x-"}},
		{"S.T.A.L.K.E.R.", []string{"s.t.a.l.k.e.r.", "s.t.a"}, []string{"stalker"}},
		{"Last Risker", []string{"s t a l k e r"}, []string{"s.t.a.l.k.e.r."}},
		{"C++ Primer", []string{"c++", "C++ primer", "+", "++"}, []string{"+++", "+ +"}},
		{"Copper Kite", nil, []string{"c++", "+"}},
		{"Salt & Static", []string{"salt and static", "&", "static & salt"}, []string{"salt+static"}},
		{"R&B", []string{"r&b"}, []string{"rb"}},
		{"100% Orbit", []string{"100%", "%", "orbit 100"}, []string{"_", "%%", "10_%"}},
		{"Who?", []string{"?", "who?", "who ?"}, []string{"!", "? !"}},
		{"Мой Дом", []string{"дом", "МОЙ"}, []string{"мои"}},
		{"Λόγος της νύχτας", []string{"ΛΌΓΟΣ", "λόγος", "ΝΎΧΤΑΣ λόγοσ"}, []string{"λογος"}},
		{"ΟΔΟΣ", []string{"οδος", "ΟΔΟΣ"}, nil},
		{"The ſhadow", []string{"SHADOW", "shadow"}, nil},
		{"", []string{""}, []string{"a", "!"}},
	} {
		for _, q := range c.in {
			if !NewSearch(q).In(c.title) {
				t.Errorf("%q isn't found in %q", q, c.title)
			}
		}
		for _, q := range c.out {
			if NewSearch(q).In(c.title) {
				t.Errorf("%q is found in %q", q, c.title)
			}
		}
	}
}

// A phrase keeps its words together and in order.
func TestPhrase(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		title, q string
		want     bool
	}{
		{"Something in the Water", "the thing", false},
		{"The Thing", " THE  thing ", true},
		{"L'Ànima del Món", "anima del mon", true},
		{"L'Ànima del Món", "mon anima", false},
		{"Lighthouse Keeper’s Diary", "house keeper's", true},
		{"Who?", "?", true},
		{"Who", "?", false},
		{"R.U.R. Again", "r.u.r. again", true},
	} {
		if got := NewPhrase(c.q).In(c.title); got != c.want {
			t.Errorf("phrase %q in %q: %v", c.q, c.title, got)
		}
	}
}

func TestCaseless(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"Ànima", "ÀNIMA", true},
		{"A\u0300nima", "ànima", true},
		{"Anima", "ànima", false},
		{"ΛΌΓΟΣ", "λόγος", true},
		{" The  Thing ", "the thing", true},
		{"Alien³", "Alien", false},
		{"Alien!", "alien", false},
	} {
		if got := Caseless(c.a) == Caseless(c.b); got != c.want {
			t.Errorf("%q and %q but for capitals: %v", c.a, c.b, got)
		}
	}
}

// Every letter is found by any other that Unicode says is it in another
// case, and a title with one is the same title.
func TestSearchCases(t *testing.T) {
	t.Parallel()
	pairs := 0
	for r := rune(1); r <= unicode.MaxRune; r++ {
		for o := unicode.SimpleFold(r); o != r; o = unicode.SimpleFold(o) {
			if unicode.IsMark(r) || unicode.IsMark(o) || r == 'ﬅ' || r == 'ﬆ' {
				continue // the iota under a Greek letter isn't a letter by itself, and the "st" ligatures have no capital
			}
			pairs++
			a, b := "x"+string(r)+"x", "x"+string(o)+"x"
			if !NewSearch(a).In(b) || !NewPhrase(a).In(b) || !Same(a)(b) {
				t.Errorf("%q (%U) isn't %q (%U)", r, r, o, o)
			}
		}
	}
	if pairs < 2000 {
		t.Errorf("%d pairs of letters checked", pairs)
	}
	if !NewSearch("ᾼδης").In("α\u0345δης") {
		t.Error("the iota under a letter differs when it's written apart")
	}
}

func TestSame(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		a, b string
		want bool
	}{
		{"marti", "Martí", true},
		{"L’ÀNIMA!", "l'anima", true},
		{"marti", "Martina", false},
		{"ΛΌΓΟΣ!", "Λόγος", true},
		{"", "", false},
		{"!", "?", false},
		{"!", "!", false},
	} {
		if got := Same(c.a)(c.b); got != c.want {
			t.Errorf("%q the same as %q: %v", c.a, c.b, got)
		}
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	for in, want := range map[string][]string{
		"Ana Ruiz":                       {"ana ruiz"},
		"Kim and Lee Ortega":             {"kim", "lee ortega"},
		"Ruiz, Ana & Sam Núñez":          {"ruiz", "ana", "sam nunez"},
		"Ana Ruiz · Orbit books":         {"ana ruiz orbit books"},
		"":                               nil,
		"Alexandra Anderson, , Sam Park": {"alexandra anderson", "sam park"},
	} {
		if got := Names(in); !slices.Equal(got, want) {
			t.Errorf("Names(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestMainAndSubtitle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ in, main, sub string }{
		{"Northbound", "Northbound", ""},
		{"Northbound: The Return", "Northbound", "The Return"},
		{"Iron Garden - Book Two: Rust", "Iron Garden", "Book Two: Rust"},
		{"Iron Garden: Book Two - Rust", "Iron Garden", "Book Two - Rust"},
		{"Deep Field — Arc 2", "Deep Field", "Arc 2"},
		{": Leading", ": Leading", ""},
		{": Leading - Part", ": Leading", "Part"},
		{"Well-Known", "Well-Known", ""},
	} {
		if got := Main(c.in); got != c.main {
			t.Errorf("Main(%q) = %q, want %q", c.in, got, c.main)
		}
		if got := Subtitle(c.in); got != c.sub {
			t.Errorf("Subtitle(%q) = %q, want %q", c.in, got, c.sub)
		}
	}
}

// An accent can come as a mark after its letter (Unicode's decomposed
// form): after a Latin letter, the mark changes nothing that compares
// the title. After another script's letter it stays, since folds has no
// plain form for that letter and the mark can tell two words apart.
func FuzzMarks(f *testing.F) {
	f.Add("Pokémon Café", 4, '\u0301')
	f.Add("L'Hivern", 1, '\u0300')
	f.Add("Final Fantasy XIV", 15, '\u0303')
	f.Add("Kim, Lee and Ortega", 3, '\u0308')
	f.Fuzz(func(t *testing.T, s string, at int, mark rune) {
		mark = '\u0300' + rune(uint32(mark)%0x70)
		rs := []rune(s)
		if at < 1 || at > len(rs) || !unicode.Is(unicode.Latin, rs[at-1]) {
			return
		}
		marked := string(rs[:at]) + string(mark) + string(rs[at:])
		if a, b := Fold(s), Fold(marked); a != b {
			t.Fatalf("Fold %q is %q, with a mark %q", s, a, b)
		}
		if a, b := Plain(s), Plain(marked); a != b {
			t.Fatalf("Plain %q is %q, with a mark %q", s, a, b)
		}
		if a, b := Names(s), Names(marked); !slices.Equal(a, b) {
			t.Fatalf("Names %q are %q, with a mark %q", s, a, b)
		}
	})
}

// A letter with an accent folds the same whichever way Unicode writes
// it: as one letter, or as a letter and its marks.
func FuzzComposed(f *testing.F) {
	for _, s := range []string{"Pokémon Café", "Hà Nội", "чайка й"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if !utf8.ValidString(s) {
			return
		}
		for _, form := range []norm.Form{norm.NFD, norm.NFC} {
			other := form.String(s)
			if a, b := Fold(s), Fold(other); a != b {
				t.Fatalf("Fold %q is %q, as %q %q", s, a, other, b)
			}
			if a, b := Plain(s), Plain(other); a != b {
				t.Fatalf("Plain %q is %q, as %q %q", s, a, other, b)
			}
			if a, b := Names(s), Names(other); !slices.Equal(a, b) {
				t.Fatalf("Names %q are %q, as %q %q", s, a, other, b)
			}
		}
	})
}

func TestOtherScriptsKeepMarks(t *testing.T) {
	t.Parallel()
	for _, p := range [][2]string{
		{"\u0447\u0430\u0438\u0306\u043a\u0430", "\u0447\u0430\u0438\u043a\u0430"}, // Cyrillic short i, decomposed, against i
		{"\u304b\u3099\u3063\u3053\u3046", "\u304b\u3063\u3053\u3046"},             // a voiced kana, decomposed, against unvoiced
		{"\u0915\u0941\u0932", "\u0915\u0932"},                                     // Devanagari with a vowel sign, against without
		{"\u043c\u043e\u0438\u0306", "\u043c\u043e\u0438"},                         // a mark at the end of a word
		{"\u043c\u043e\u0439", "\u043c\u043e\u0438"},                               // the same word, precomposed
	} {
		if Fold(p[0]) == Fold(p[1]) {
			t.Errorf("%q folds like %q", p[0], p[1])
		}
	}
}

// A spacing mark (Unicode's Mc, with a combining class of its own) can
// sort between a Latin letter and its accent; the accent still belongs
// to the letter. The mark itself stays, as a letter's part of the word.
func TestAccentBehindSpacingMark(t *testing.T) {
	t.Parallel()
	const virama = "\U0001134d"
	if got, want := Fold("0A\u0303"+virama), Fold("0a"+virama); got != want {
		t.Errorf("Fold with an accent behind a spacing mark = %q, want %q", got, want)
	}
	if got := Fold("0a" + virama); got != "0a"+virama {
		t.Errorf("Fold dropped the spacing mark: %q", got)
	}
}

func TestNumbered(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]string{
		"The Room":               "the room",
		"Café™ Orbit: Part  VII": "cafe orbit part 7",
		"L'Hivern II":            "lhivern 2",
		"Mega X":                 "mega x",
		"???":                    "",
	} {
		if got := Numbered(in); got != want {
			t.Errorf("Numbered(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRoman(t *testing.T) {
	t.Parallel()
	if got := Roman("orbit 2 part 14 of 21 in 5"); got != "orbit ii part xiv of 21 in 5" {
		t.Errorf("Roman = %q", got)
	}
}
