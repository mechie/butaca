package store

import (
	"testing"
	"time"
)

func TestMonthNo(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ year, month int }{{2025, 1}, {2025, 12}, {2026, 1}} {
		m := monthIn(c.year, c.month)
		if m.year() != c.year || m.month() != c.month {
			t.Errorf("%v: %d-%d", c, m.year(), m.month())
		}
		if first := time.Date(c.year, time.Month(c.month), 1, 0, 0, 0, 0, time.UTC); m != monthAt(first) || !m.first().Equal(first) || !m.over().Equal(first.AddDate(0, 1, 0)) {
			t.Errorf("%v: from %v, over %v", c, m.first(), m.over())
		}
	}
	if monthIn(2026, 1)-monthIn(2025, 12) != 1 {
		t.Error("January doesn't follow December")
	}
}
