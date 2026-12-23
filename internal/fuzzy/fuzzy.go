// Package fuzzy handles partial dates: a year, a year and month, or a full
// date, stored as YYYY, YYYY-MM or YYYY-MM-DD. They are local calendar
// dates with no time zone, and sort correctly as strings.
package fuzzy

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Date is a validated fuzzy date, or "" for none.
type Date string

// Precision is how much of a Date is known.
type Precision int

const (
	None Precision = iota
	Year
	Month
	Day
)

var ErrInvalid = errors.New("invalid date")

// Parse validates s (YYYY, YYYY-MM or YYYY-MM-DD, years 1000–2999, as the
// schema allows). An empty string is the empty Date.
func Parse(s string) (Date, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	var layout string
	switch len(s) {
	case 4:
		layout = "2006"
	case 7:
		layout = "2006-01"
	case 10:
		layout = "2006-01-02"
	default:
		return "", fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	t, err := time.Parse(layout, s)
	if err != nil || t.Format(layout) != s || t.Year() < 1000 || t.Year() > 2999 {
		return "", fmt.Errorf("%w: %q", ErrInvalid, s)
	}
	return Date(s), nil
}

// FromParts builds a Date from form fields: a year, an optional month and
// an optional day. A day without a month is an error.
func FromParts(year, month, day string) (Date, error) {
	year, month, day = strings.TrimSpace(year), strings.TrimSpace(month), strings.TrimSpace(day)
	if year == "" {
		if month != "" || day != "" {
			return "", fmt.Errorf("%w: month or day without a year", ErrInvalid)
		}
		return "", nil
	}
	s := year
	if month != "" || day != "" {
		if y, err := Parse(year); err != nil || y.Precision() != Year {
			return "", fmt.Errorf("%w: year %q", ErrInvalid, year)
		}
	}
	if month != "" {
		m, err := strconv.Atoi(month)
		if err != nil {
			return "", fmt.Errorf("%w: month %q", ErrInvalid, month)
		}
		s += fmt.Sprintf("-%02d", m)
		if day != "" {
			d, err := strconv.Atoi(day)
			if err != nil {
				return "", fmt.Errorf("%w: day %q", ErrInvalid, day)
			}
			s += fmt.Sprintf("-%02d", d)
		}
	} else if day != "" {
		return "", fmt.Errorf("%w: day without a month", ErrInvalid)
	}
	return Parse(s)
}

func (d Date) Precision() Precision {
	switch len(d) {
	case 4:
		return Year
	case 7:
		return Month
	case 10:
		return Day
	}
	return None
}

// Year returns d's year, or 0 for the empty Date.
func (d Date) Year() int {
	if len(d) < 4 {
		return 0
	}
	y, _ := strconv.Atoi(string(d[:4]))
	return y
}

// Month returns d's month (1–12), or 0 if unknown.
func (d Date) Month() int {
	if len(d) < 7 {
		return 0
	}
	m, _ := strconv.Atoi(string(d[5:7]))
	return m
}

// Day returns d's day of the month, or 0 if unknown.
func (d Date) Day() int {
	if len(d) < 10 {
		return 0
	}
	v, _ := strconv.Atoi(string(d[8:10]))
	return v
}

// Before reports whether d is before e at the coarser of their two
// precisions, so 2019-03 is not before 2019. Empty dates are never before
// anything.
func (d Date) Before(e Date) bool {
	if d == "" || e == "" {
		return false
	}
	n := min(len(d), len(e))
	return d[:n] < e[:n]
}

// Compare orders d and e as strings (2019 < 2019-03 < 2019-03-14 <
// 2019-04), with the empty date after every other.
func (d Date) Compare(e Date) int {
	switch {
	case d == e:
		return 0
	case d == "":
		return 1
	case e == "":
		return -1
	}
	return strings.Compare(string(d), string(e))
}

// MonthOf returns the date for t's month: "today's month" for a form default.
func MonthOf(t time.Time) Date { return Date(t.Format("2006-01")) }

func DayOf(t time.Time) Date { return Date(t.Format("2006-01-02")) }

// Null returns d as a value for a nullable column.
func (d Date) Null() any {
	if d == "" {
		return nil
	}
	return string(d)
}
