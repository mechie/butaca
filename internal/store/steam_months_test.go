package store

import (
	"maps"
	"testing"
	"time"
)

func TestPlayByMonth(t *testing.T) {
	t.Parallel()
	mar, apr := monthIn(2025, 3), monthIn(2025, 4)
	marchOver := time.Date(2025, 4, 1, 0, 0, 0, 0, time.UTC)
	play := func(m monthNo, n int64) monthPlay { return monthPlay{appMonth{1, m}, n, false} }
	skip := func(m monthNo, n int64) monthPlay { return monthPlay{appMonth{1, m}, n, true} }
	for _, c := range []struct {
		name         string
		replay, seen []monthPlay
		read         time.Time
		want         map[monthNo]int64
	}{
		{"nothing", nil, nil, time.Time{}, nil},
		{"replay only", []monthPlay{play(mar, 60)}, nil, marchOver, map[monthNo]int64{mar: 60}},
		{"growth only, year never read", nil, []monthPlay{play(mar, 60), play(mar, 5)}, time.Time{}, map[monthNo]int64{mar: 65}},
		{"never added", []monthPlay{play(mar, 60)}, []monthPlay{play(mar, 60)}, time.Time{}, map[monthNo]int64{mar: 60}},
		{"read as the month ends: Replay's, though lower", []monthPlay{play(mar, 60)}, []monthPlay{play(mar, 90)}, marchOver, map[monthNo]int64{mar: 60}},
		{"read just before it ends: the larger", []monthPlay{play(mar, 60)}, []monthPlay{play(mar, 90)}, marchOver.Add(-time.Second), map[monthNo]int64{mar: 90}},
		{"Replay saw more of an unfinished month", []monthPlay{play(mar, 90)}, []monthPlay{play(mar, 60)}, marchOver.Add(-time.Second), map[monthNo]int64{mar: 90}},
		{"a finished month Replay lacks has no play", nil, []monthPlay{play(mar, 60), play(apr, 30)}, marchOver, map[monthNo]int64{apr: 30}},
		{"skipped, in Replay", []monthPlay{play(mar, 60)}, []monthPlay{skip(mar, 20)}, marchOver, map[monthNo]int64{mar: 40}},
		{"skipped, as syncs saw it", nil, []monthPlay{play(mar, 60), skip(mar, 20)}, time.Time{}, map[monthNo]int64{mar: 60}},
		{"all skipped", []monthPlay{play(mar, 20)}, []monthPlay{skip(mar, 20)}, marchOver, nil},
		{"skipped more than Replay has", []monthPlay{play(mar, 10)}, []monthPlay{skip(mar, 20)}, marchOver, nil},
	} {
		got := map[monthNo]int64{}
		for k, n := range playByMonth(c.replay, c.seen, map[int]time.Time{2025: c.read}) {
			got[k.month] = n
		}
		if !maps.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}

func TestPlayByMonthApart(t *testing.T) {
	t.Parallel()
	mar := monthIn(2025, 3)
	got := playByMonth([]monthPlay{{appMonth{1, mar}, 10, false}}, []monthPlay{{appMonth{2, mar}, 20, false}, {appMonth{1, mar + 12}, 30, false}},
		map[int]time.Time{2025: {}})
	if want := map[appMonth]int64{{1, mar}: 10, {2, mar}: 20, {1, mar + 12}: 30}; !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}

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
