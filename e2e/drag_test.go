package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"sync"
	"testing"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"
)

// fingers puts fingers on the screen or moves them: points are those on it
// after that, each with its own ID. TouchEnd and TouchCancel, which take
// none, end them all: the browser can't be told to lift one of several.
func (s *session) fingers(typ input.DispatchTouchEventType, points ...*input.TouchPoint) {
	s.t.Helper()
	step(s, string(typ), chromedp.Func(func(ctx context.Context, tg *chromedp.Target) error {
		if points == nil {
			points = []*input.TouchPoint{} // the browser wants a list
		}
		_, err := cdp.Call(ctx, tg, input.DispatchTouchEvent, input.DispatchTouchEventParams{Type: typ, TouchPoints: points})
		return err
	}))
}

func finger(id, x, y float64) *input.TouchPoint { return &input.TouchPoint{X: x, Y: y, ID: &id} }

// middle is the middle of an element, on the screen.
func (s *session) middle(sel string) (x, y float64) {
	s.t.Helper()
	arg, _ := json.Marshal(sel)
	at := s.numbers(`(r => [r.x + r.width / 2, r.y + r.height / 2])(document.querySelector(` + string(arg) + `).getBoundingClientRect())`)
	return at[0], at[1]
}

func handle(id string) string { return `ol[data-reorder] ` + row(id) + ` [data-hook=handle]` }

// countDrops says how often the page has sent the app a row's drop.
func (s *session) countDrops() (of func(id string) int) {
	var mu sync.Mutex
	sent := map[string]int{}
	s.hold(func(r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		sent[r.URL.Path]++
		return false
	})
	return func(id string) int {
		mu.Lock()
		defer mu.Unlock()
		return sent["/entries/"+id+"/move"]
	}
}

// watchLeaving counts in window.asked what asks to be told when the page is
// left.
const watchLeaving = `(() => {
	window.asked = 0;
	const [add, remove] = [window.addEventListener, window.removeEventListener];
	const on = new Set();
	window.addEventListener = function (type, f, ...rest) {
		if (type === "beforeunload") { on.add(f); window.asked = on.size; }
		return add.call(this, type, f, ...rest);
	};
	window.removeEventListener = function (type, f, ...rest) {
		if (type === "beforeunload") { on.delete(f); window.asked = on.size; }
		return remove.call(this, type, f, ...rest);
	};
})()`

// A finger held near the screen's top or bottom scrolls the list, so a row
// reaches places that weren't on the screen; anywhere else it doesn't.
func TestDragPastTheScreen(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	id := ids[1]
	drops := s.countDrops()
	at := func() float64 { return s.numbers(`[scrollY]`)[0] }
	place := func() int { return slices.Index(s.attrs(backlogRows, "data-id"), id) }
	off := int(s.numbers(`[[...document.querySelectorAll('` + backlogRows + `')].findIndex(r => r.getBoundingClientRect().top > innerHeight)]`)[0])
	if off < 0 {
		t.Fatalf("all %d rows are on the screen", len(ids))
	}
	x, y := s.middle(handle(id))
	s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, y))
	wiggle := 0.0
	hold := func(y float64) {
		wiggle = 1 - wiggle // a finger is never quite still
		s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x+wiggle, y))
	}
	s.eventually("the row to pass those on the screen", func(context.Context) bool {
		hold(screenH - 90)
		return place() >= off
	})
	hold(screenH / 2)
	s.settle()
	down := at()
	if down == 0 {
		t.Error("nothing scrolled")
	}
	for range 4 {
		hold(screenH / 2)
	}
	s.settle()
	if now := at(); now != down {
		t.Errorf("in the middle of the screen it scrolled from %v to %v", down, now)
	}
	s.eventually("the list to scroll back up", func(context.Context) bool {
		hold(30)
		return at() == 0
	})
	s.eventually("the row to go down again", func(context.Context) bool {
		hold(screenH - 90)
		return at() > 0 && place() > 1
	})
	s.fingers(input.DispatchTouchEventTypeTouchEnd)
	s.eventually("the drop sent", func(context.Context) bool { return drops(id) == 1 })
	want := s.attrs(backlogRows, "data-id")
	s.reloadUntil("the drop saved", "/backlog", func() bool { return slices.Equal(s.attrs(backlogRows, "data-id"), want) })
}

// A second finger on the list neither moves nor drops the row the first
// one drags.
func TestDragWithASecondFinger(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	drops := s.countDrops()
	x, y := s.middle(handle(ids[1]))
	_, below := s.middle(row(ids[2]))
	_, far := s.middle(row(ids[4]))
	order := func(when string, want ...string) {
		t.Helper()
		s.settle()
		if got := s.attrs(backlogRows, "data-id")[:len(want)]; !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", when, got, want)
		}
		if s.count(row(ids[1])+`.dragging`) != 1 || drops(ids[1]) != 0 {
			t.Errorf("%s: the row was let go of", when)
		}
	}
	below += 20 // past the middle of the row
	s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, y))
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, below))
	moved := []string{ids[0], ids[2], ids[1], ids[3], ids[4]}
	order("one finger", moved...)
	s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, below), finger(1, x+100, far))
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, below), finger(1, x+100, far+25))
	order("another moving", moved...)
	step(s, "the other lifted", chromedp.Evaluate[bool](`document.querySelector('`+row(ids[4])+`').dispatchEvent(
		new PointerEvent("pointerup", { pointerId: 999, bubbles: true }))`))
	order("the other lifted", moved...)
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, far+25))
	order("the first moving on", ids[0], ids[2], ids[3], ids[4], ids[1])
	s.fingers(input.DispatchTouchEventTypeTouchEnd)
	s.eventually("the drop sent", func(context.Context) bool { return drops(ids[1]) == 1 })
	if s.count(`.dragging`) != 0 {
		t.Error("the row still looks held")
	}
}

// The browser taking the gesture over drops the row where it is, and
// nothing moves it any more.
func TestDragTakenOver(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	drops := s.countDrops()
	x, y := s.middle(handle(ids[3]))
	_, to := s.middle(row(ids[1]))
	s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, y))
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, to-20))
	s.fingers(input.DispatchTouchEventTypeTouchCancel)
	s.eventually("the drop sent", func(context.Context) bool { return drops(ids[3]) == 1 })
	if s.count(`.dragging`) != 0 {
		t.Error("the row still looks held")
	}
	s.reloadUntil("the drop saved", "/backlog", func() bool {
		return slices.Equal(s.attrs(backlogRows, "data-id")[:4], []string{ids[0], ids[3], ids[1], ids[2]})
	})
}

// A row put back where it was is no drop. One moved is saved without the
// page being drawn again, or left asking to be told when it's left, which
// keeps some browsers from having it ready for Back; and pages kept so
// can tell they're out of date (app.js's changedSince).
func TestDropLeavesThePage(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog")
	step(s, "watch the page", chromedp.Evaluate[any](watchLeaving))
	asked := func() float64 { return s.numbers(`[window.asked ?? -1]`)[0] }
	ids := s.attrs(backlogRows, "data-id")
	drops := s.countDrops()
	step(s, "forget earlier changes", chromedp.Evaluate[any](`sessionStorage.removeItem("changed")`))

	x, y := s.middle(handle(ids[0]))
	_, to := s.middle(row(ids[1]))
	s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, y))
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, to+20))
	s.settle()
	if got := s.attrs(backlogRows, "data-id"); got[0] != ids[1] {
		t.Errorf("dragged below %s, the first is %s", ids[1], got[0])
	}
	_, top := s.middle(row(ids[1]))
	s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, top-20))
	s.fingers(input.DispatchTouchEventTypeTouchEnd)
	s.settle()
	if got := s.attrs(backlogRows, "data-id"); !slices.Equal(got, ids) || asked() != 0 {
		t.Errorf("put back, %v, want %v; %v listeners", got, ids, asked())
	}

	s.dragRow(ids[0], ids[1], 0.75)
	s.eventually("the drop sent", func(context.Context) bool { return drops(ids[0]) == 1 })
	s.eventually("the drop saved", func(context.Context) bool { return asked() == 0 })
	s.settle()
	if asked() != 0 {
		t.Error("the page was drawn again")
	}
	if n := drops(ids[0]); n != 1 {
		t.Errorf("%d drops sent, want only the last", n)
	}
	if s.numbers(`[Number(sessionStorage.getItem("changed"))]`)[0] == 0 {
		t.Error("other pages can't tell that something changed")
	}
}

// The rows that change places glide there, and only those, unless the
// user asked for less motion.
func TestDragGlides(t *testing.T) {
	s := start(t, seeded)
	s.open("/backlog")
	ids := s.attrs(backlogRows, "data-id")
	step(s, "watch what glides", chromedp.Evaluate[any](`(() => {
		window.glides = [];
		const animate = Element.prototype.animate;
		Element.prototype.animate = function (frames, ...rest) {
			window.glides.push(this.dataset.id + (frames.transform[0].includes("(-") ? " down" : " up"));
			return animate.call(this, frames, ...rest);
		};
	})()`))
	drag := func(id, onto string, want ...string) {
		t.Helper()
		below := slices.Index(s.attrs(backlogRows, "data-id"), onto)
		x, y := s.middle(handle(id))
		_, to := s.middle(row(onto))
		s.fingers(input.DispatchTouchEventTypeTouchStart, finger(0, x, y))
		s.fingers(input.DispatchTouchEventTypeTouchMove, finger(0, x, to+20))
		s.fingers(input.DispatchTouchEventTypeTouchEnd)
		s.settle()
		if got := step(s, "what glided", chromedp.Evaluate[[]string](`window.glides.splice(0)`)); !slices.Equal(got, want) {
			t.Errorf("%s below %s: %v glided, want %v", id, onto, got, want)
		}
		if now := s.attrs(backlogRows, "data-id"); now[below] != id {
			t.Errorf("%s didn't go below %s: %v", id, onto, now)
		}
	}
	drag(ids[0], ids[1], ids[0]+" down", ids[1]+" up")
	s.emulate(tourSetup{name: "reduced motion", width: screenW, height: screenH, mobile: true})
	drag(ids[2], ids[3])
}

// A mouse is one pointer all along: a row dropped is let go of, whatever
// it does next. Dropped last in a list of one type, a row goes to the
// bottom of the whole backlog.
func TestDragByMouse(t *testing.T) {
	s := start(t, seeded)
	s.emulate(tourSetup{name: "desktop", width: 1280, height: 800})
	s.open("/backlog?type=movie")
	ids := s.attrs(backlogRows, "data-id")
	if len(ids) < 3 {
		t.Fatalf("%d movies, want 3", len(ids))
	}
	last := len(ids) - 1
	mouse := func(typ input.DispatchMouseEventType, x, y float64) {
		t.Helper()
		step(s, string(typ), chromedp.MouseEvent(typ, x, y, chromedp.ButtonLeft))
	}
	drag := func(id, onto string) {
		t.Helper()
		x, y := s.middle(handle(id))
		_, to := s.middle(row(onto))
		mouse(input.DispatchMouseEventTypeMousePressed, x, y)
		mouse(input.DispatchMouseEventTypeMouseMoved, x, to+15)
		mouse(input.DispatchMouseEventTypeMouseReleased, x, to+15)
		s.settle()
	}
	drops := s.countDrops()
	drag(ids[0], ids[1])
	s.eventually("the first row's drop sent", func(context.Context) bool { return drops(ids[0]) == 1 })
	drag(ids[1], ids[last])
	want := append(append([]string{ids[0]}, ids[2:]...), ids[1])
	if got := s.attrs(backlogRows, "data-id"); !slices.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
	s.eventually("the second row's drop sent", func(context.Context) bool { return drops(ids[1]) == 1 })
	s.reloadUntil("it at the bottom of the backlog", "/backlog", func() bool {
		all := s.attrs(backlogRows, "data-id")
		return all[len(all)-1] == ids[1]
	})
	if a, b := drops(ids[0]), drops(ids[1]); a != 1 || b != 1 {
		t.Errorf("dropped %d and %d times, want once each", a, b)
	}
}
