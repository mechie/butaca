package fuzzy

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestParse(t *testing.T) {
	for _, ok := range []string{"", "2019", "2019-03", "2019-03-14", "2024-02-29", "1000", "2999-12-31"} {
		d, err := Parse(ok)
		if err != nil || string(d) != ok {
			t.Errorf("Parse(%q) = %q, %v", ok, d, err)
		}
	}
	for _, bad := range []string{"19", "2019-13", "2019-00", "2019-3", "2019-02-30", "2023-02-29", "2019/03", "march", "0999", "3000", "2019-03-14T00:00", "+201"} {
		if _, err := Parse(bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("Parse(%q) accepted", bad)
		}
	}
	if d, err := Parse(" 2019 "); err != nil || d != "2019" {
		t.Errorf("spaces: %q %v", d, err)
	}
}

func TestFromParts(t *testing.T) {
	cases := []struct {
		y, m, d string
		want    Date
		ok      bool
	}{
		{"", "", "", "", true},
		{"2019", "", "", "2019", true},
		{"2019", "3", "", "2019-03", true},
		{"2019", "03", "4", "2019-03-04", true},
		{"2019", "", "4", "", false},
		{"", "3", "", "", false},
		{"2019", "13", "", "", false},
		{"2019", "2", "30", "", false},
		{"2019", "x", "", "", false},
		{"2019-02", "3", "", "", false},
		{"2019-02", "", "3", "", false},
		{"2019-02-03", "4", "5", "", false},
		{"twenty", "3", "", "", false},
	}
	for _, c := range cases {
		got, err := FromParts(c.y, c.m, c.d)
		if (err == nil) != c.ok || got != c.want {
			t.Errorf("FromParts(%q,%q,%q) = %q, %v", c.y, c.m, c.d, got, err)
		}
	}
}

func TestParts(t *testing.T) {
	d := Date("2019-03-14")
	if d.Year() != 2019 || d.Month() != 3 || d.Day() != 14 || d.Precision() != Day {
		t.Errorf("parts of %s", d)
	}
	if e := Date("2019"); e.Month() != 0 || e.Day() != 0 || e.Precision() != Year {
		t.Errorf("parts of %s", e)
	}
	if e := Date(""); e.Year() != 0 || e.Precision() != None || e.Null() != nil {
		t.Error("empty date")
	}
}

func TestBefore(t *testing.T) {
	cases := []struct {
		a, b Date
		want bool
	}{
		{"2019", "2020", true},
		{"2019-03", "2019", false},
		{"2019", "2019-03", false},
		{"2019-02", "2019-03-01", true},
		{"2019-03-14", "2019-03", false},
		{"", "2019", false},
	}
	for _, c := range cases {
		if got := c.a.Before(c.b); got != c.want {
			t.Errorf("%q.Before(%q) = %v", c.a, c.b, got)
		}
	}
}

func TestSortsAsStrings(t *testing.T) {
	ds := []string{"2019-03-14", "2018", "2019", "2019-03"}
	slices.Sort(ds)
	if want := []string{"2018", "2019", "2019-03", "2019-03-14"}; !slices.Equal(ds, want) {
		t.Errorf("%v", ds)
	}
}

func TestOf(t *testing.T) {
	now := time.Date(2026, 1, 5, 23, 0, 0, 0, time.UTC)
	if MonthOf(now) != "2026-01" || DayOf(now) != "2026-01-05" {
		t.Error(MonthOf(now), DayOf(now))
	}
}

func TestCompare(t *testing.T) {
	ds := []Date{"", "2020-01-02", "2019", "2019-03", "2020"}
	slices.SortFunc(ds, Date.Compare)
	if want := []Date{"2019", "2019-03", "2020", "2020-01-02", ""}; !slices.Equal(ds, want) {
		t.Errorf("%v", ds)
	}
}

func TestMonthOfAYearMonth(t *testing.T) {
	if d := Date("2019-03"); d.Month() != 3 || d.Day() != 0 || d.Precision() != Month {
		t.Errorf("parts of %s", d)
	}
	if d := Date("2019-1"); d.Month() != 0 {
		t.Errorf("month of a short date: %d", d.Month())
	}
}
