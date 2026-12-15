package web

import (
	"fmt"
	"sync"
	"time"
)

// Limits on what one connection may do, on top of the read limits
// (docs/research/providers.md, "Assistants' budgets").
var (
	writesLimit = limit{"writes", 30, 500}
	lookupLimit = limit{"provider lookups", 10, 200}
	importLimit = limit{"imported titles", 50, 200}
)

// limit is a budget a connection spends: so many a minute and a day.
type limit struct {
	what           string
	perMinute, day int
}

// budgets count what each grant spent, in memory like the read limits
// (decision "Rate limits in memory"): a restart forgives.
type budgets struct {
	mu  sync.Mutex
	now func() time.Time
	m   map[string]*budget
}

type budget struct {
	minute, day     time.Time // when each window started
	inMinute, inDay int
}

// spend is n of a limit's budget.
type spend struct {
	l limit
	n int
}

// take spends n of grant's l, or says when to try again.
func (b *budgets) take(grant int64, l limit, n int) error {
	return b.takeAll(grant, spend{l, n})
}

// takeAll spends all of spends or, if one is spent already, none.
func (b *budgets) takeAll(grant int64, spends ...spend) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	cs := make([]*budget, len(spends))
	for i, sp := range spends {
		key := fmt.Sprint(grant, sp.l.what)
		c, ok := b.m[key]
		if !ok {
			c = &budget{minute: now, day: now}
			b.m[key] = c
		}
		if now.Sub(c.minute) >= time.Minute {
			c.minute, c.inMinute = now, 0
		}
		if now.Sub(c.day) >= 24*time.Hour {
			c.day, c.inDay = now, 0
		}
		switch {
		case c.inDay+sp.n > sp.l.day:
			return fmt.Errorf("this connection's %s for today are spent (%d a day): try again after %s UTC",
				sp.l.what, sp.l.day, c.day.Add(24*time.Hour).UTC().Format("15:04"))
		case c.inMinute+sp.n > sp.l.perMinute:
			return fmt.Errorf("too many %s this minute (%d a minute): try again in a minute", sp.l.what, sp.l.perMinute)
		}
		cs[i] = c
	}
	for i, sp := range spends {
		cs[i].inMinute += sp.n
		cs[i].inDay += sp.n
	}
	return nil
}
