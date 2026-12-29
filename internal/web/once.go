package web

import (
	"cmp"
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"net/http"
	"sync"
	"time"
)

// onceForms remembers the forms that saved something new, so that one
// sent again doesn't save it twice: its answer was lost and it was tried
// again (by the browser itself, even), or it was tapped twice (decision
// "A form sent again saves once"). They're the forms drawn with a key of
// their own (the "once" template).
type onceForms struct {
	mu sync.Mutex
	// Those sent since then, and those last sent in the onceKept before it,
	// which are forgotten when the next one starts.
	since        time.Time
	kept, before map[onceKey]*onceForm
}

// onceKey is the hash of whose form it is, where it's sent and its key.
type onceKey [sha256.Size]byte

// A onceForm is locked while it's being saved, so another like it waits
// for the first's answer.
type onceForm struct {
	sync.Mutex
	says    [sha256.Size]byte // what it said, once saved
	to      string            // the page that saving it led to; "" until then
	cookies []string          // that answer's: its toast
}

// onceKept is how long a form is remembered at least, since it was last
// sent: a phone put away after a failed save may only try again the next
// morning.
const onceKept = 24 * time.Hour

// of is the form with that key, new unless it was sent before.
func (o *onceForms) of(key onceKey, clock func() time.Time) *onceForm {
	o.mu.Lock()
	defer o.mu.Unlock()
	now := clock()
	if gone := now.Sub(o.since); gone > onceKept {
		if gone > 2*onceKept { // nothing was sent in the one just gone
			o.kept = nil
		}
		o.since, o.kept, o.before = now, map[onceKey]*onceForm{}, o.kept
	}
	f := o.kept[key]
	if f == nil {
		f = cmp.Or(o.before[key], &onceForm{})
		o.kept[key] = f
	}
	return f
}

// once has next answer a form, unless that form has saved something
// already: then it's answered as the first time, or, if it says something
// else by now, with a toast that this wasn't saved. A refused or failed
// form can be sent again as usual.
func (s *server) once(w http.ResponseWriter, r *http.Request, next http.Handler) {
	key := r.PostForm.Get("once")
	if key == "" {
		next.ServeHTTP(w, r)
		return
	}
	form := maps.Clone(r.PostForm)
	form.Del("n") // how many rows the list around it shows, which app.js keeps up
	says := sha256.Sum256([]byte(form.Encode()))
	f := s.sent.of(sha256.Sum256(fmt.Appendf(nil, "%d %q %q", userID(r), r.URL.Path, key)), s.now)
	f.Lock()
	defer f.Unlock()
	if f.to != "" {
		if f.says == says {
			for _, c := range f.cookies {
				w.Header().Add("Set-Cookie", c)
			}
		} else {
			s.setToast(w, toast{Msg: "toast.saved_before"})
		}
		seeOther(w, r, f.to)
		return
	}
	// The browser going away mustn't stop it halfway, saved but taken for
	// failed.
	next.ServeHTTP(w, r.WithContext(context.WithoutCancel(r.Context())))
	// Only a form that was saved leads to another page.
	if to := cmp.Or(w.Header().Get(goHeader), w.Header().Get("Location")); to != "" {
		f.says, f.to, f.cookies = says, to, w.Header().Values("Set-Cookie")
	}
}
