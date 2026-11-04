package fuzzy

import (
	"strconv"
	"testing"
)

// Every date a form sends goes through FromParts. What it accepts is a
// valid Date that reads back as itself, with the parts it was given.
func FuzzFromParts(f *testing.F) {
	for _, p := range [][3]string{{"2024", "3", "9"}, {"2024", "", ""}, {"1999", "12", ""}, {"2024", "2", "30"},
		{"", "3", ""}, {"2024", "", "5"}, {" 2024 ", "+3", "007"}, {"0999", "1", "1"}, {"2024", "-1", ""}} {
		f.Add(p[0], p[1], p[2])
	}
	f.Fuzz(func(t *testing.T, year, month, day string) {
		d, err := FromParts(year, month, day)
		if err != nil || d == "" {
			return
		}
		if again, err := Parse(string(d)); err != nil || again != d {
			t.Fatalf("FromParts(%q, %q, %q) = %q, which parses as %q, %v", year, month, day, d, again, err)
		}
		if y, _ := strconv.Atoi(year[len(year)-4:]); d.Year() < 1000 || d.Year() > 2999 || (len(year) == 4 && d.Year() != y) {
			t.Fatalf("FromParts(%q, %q, %q) = %q: year %d", year, month, day, d, d.Year())
		}
		if d.Compare(d) != 0 || d.Before(d) {
			t.Fatalf("%q isn't equal to itself", d)
		}
	})
}
