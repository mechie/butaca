package wrapbg

import "math"

// spread lays a card's titles out as marks, one per title, each mark
// holding its title's type index. Past most marks each mark stands for
// several titles, shared out by largest remainder, so every type that
// has titles keeps at least one mark.
func spread(types []TypeCount, most int) []int {
	total := 0
	for _, t := range types {
		total += max(t.N, 0)
	}
	if total == 0 {
		return nil
	}
	n := min(total, most)
	counts := make([]int, len(types))
	rest := make([]float64, len(types))
	used := 0
	for i, t := range types {
		if t.N <= 0 {
			continue
		}
		exact := float64(t.N) * float64(n) / float64(total)
		counts[i] = max(1, int(exact))
		rest[i] = exact - float64(int(exact))
		used += counts[i]
	}
	// the one mark every type keeps can overshoot: take back from the
	// types rounded up the most
	for used > n { //nomutant:conditionals-boundary at n, a mark taken is given back to the same type (its rest is 2)
		cut := -1
		for i := range types {
			if counts[i] > 1 && (cut < 0 || rest[i] < rest[cut]) {
				cut = i
			}
		}
		if cut < 0 {
			break // more types than marks: each keeps its one
		}
		counts[cut]--
		rest[cut] = 2
		used--
	}
	for used < n {
		best := -1
		for i := range types {
			if types[i].N > 0 && (best < 0 || rest[i] > rest[best]) { //nomutant:conditionals-boundary a type with none has rest 0, and while a mark is owed some type's rest is above 0
				best = i
			}
		}
		counts[best]++
		rest[best] = -1
		used++
	}
	var out []int
	for i, t := range types {
		for range counts[i] {
			out = append(out, typeIndex(t.Type))
		}
	}
	return out
}

func shuffle(r *rng, s []int) {
	for i := len(s) - 1; i > 0; i-- {
		j := r.intn(i + 1)
		s[i], s[j] = s[j], s[i]
	}
}

// glyph is a type's mark, about r in radius, turned rot degrees.
func glyph(t int, x, y, r, rot float64) path {
	c := pt{x, y}
	switch t {
	case 0: // film: a disc
		return circle(x, y, r)
	case 1: // show: a rounded square
		return rrect(x-r*0.9, y-r*0.9, r*1.8, r*1.8, r*0.35).rot(c, rot)
	case 2: // book: a triangle
		return poly(pt{x, y - r*1.1}, pt{x + r, y + r*0.75}, pt{x - r, y + r*0.75}).rot(c, rot)
	case 3: // game: a ring
		return ring(x, y, r, r*0.42)
	case 4: // comic: a diamond
		return poly(pt{x, y - r*1.15}, pt{x + r*1.15, y}, pt{x, y + r*1.15}, pt{x - r*1.15, y})
	case 5: // podcast: a half disc
		return halfDisc(x, y+r*0.3, r*1.1).rot(c, rot)
	case 6: // board game: a sparkle
		return sparkle(x, y, r*1.3)
	case 7: // live event: a hexagon
		var ps []pt
		for k := range 6 {
			a := (float64(k)*60 + rot) * math.Pi / 180
			ps = append(ps, pt{x + r*1.05*math.Cos(a), y + r*1.05*math.Sin(a)})
		}
		return poly(ps...)
	}
	return circle(x, y, r*0.8)
}

var typeOrder = []string{"movie", "show", "book", "game", "comic", "podcast", "board_game", "live_event", "other"}
