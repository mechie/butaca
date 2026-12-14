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

// take spends n of grant's l, or says when to try again.
func (b *budgets) take(grant int64, l limit, n int) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := fmt.Sprint(grant, l.what)
	now := b.now()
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
	case c.inDay+n > l.day:
		return fmt.Errorf("this connection's %s for today are spent (%d a day): try again after %s UTC",
			l.what, l.day, c.day.Add(24*time.Hour).UTC().Format("15:04"))
	case c.inMinute+n > l.perMinute:
		return fmt.Errorf("too many %s this minute (%d a minute): try again in a minute", l.what, l.perMinute)
	}
	c.inMinute += n
	c.inDay += n
	return nil
}
