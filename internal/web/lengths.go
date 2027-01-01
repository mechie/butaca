package web

import (
	"github.com/mechie/butaca/internal/i18n"
	"github.com/mechie/butaca/internal/store"
)

// runtime says how long minutes are: "45min", "2h 12min", and whole
// hours from 10h, where minutes stop mattering; "" for unknown.
func runtime(p *i18n.Printer, minutes int) string {
	switch {
	case minutes <= 0:
		return ""
	case minutes < 60:
		return p.T("length.min", minutes)
	case minutes < 10*60 && minutes%60 != 0:
		return p.T("length.h_min", minutes/60, minutes%60)
	}
	return hours(p, minutes)
}

// hours is minutes in whole hours, rounded: "212h".
func hours(p *i18n.Printer, minutes int) string {
	return p.T("length.h", p.Int((minutes+30)/60))
}

// sitting is how long one sitting of a backlog entry takes: "2h 12min",
// "47min an episode"; "" for unknown.
func sitting(p *i18n.Printer, r store.BacklogRow) string {
	m := runtime(p, r.Sitting)
	if m != "" && r.Type == "show" {
		return p.T("fits.episode", m)
	}
	return m
}

// episodes is a season's or show's episode count, short: "10 ep", "6 of
// 8 ep out" while it airs, "6 ep out" while its total isn't known; ""
// when nothing is out.
func episodes(p *i18n.Printer, l store.Length) string {
	switch {
	case l.Aired <= 0:
		return ""
	case l.Episodes > l.Aired:
		return p.T("length.ep_aired_of", l.Aired, l.Episodes)
	case l.Episodes == 0:
		return p.T("length.ep_aired", l.Aired)
	}
	return p.T("length.ep", l.Episodes)
}
