package monitor

import (
	"iter"
	"math"
)

// area is a part of the screen: columns x0 ≤ x < x1 of lines y0 ≤ y < y1.
type area struct{ x0, y0, x1, y1 int }

func (a area) has(x, y int) bool { return x >= a.x0 && x < a.x1 && y >= a.y0 && y < a.y1 }

// wide is a whole line, from y0 to y1, for zones that take any column.
func wide(y0, y1 int) area { return area{math.MinInt, y0, math.MaxInt, y1} }

// A zone is something on screen a tap can hit; each kind keeps what a tap on it does.
type zone interface{ area() area }

func (r rect) area() area    { return area{r.x, r.y, r.x + r.w, r.y + r.h} } // a panel's box
func (b button) area() area  { return area{b.x0, b.y, b.x1, b.y + 1} }       // a footer button, a tab
func (h hit) area() area     { return wide(h.y0, h.y1) }                     // a card of the small board
func (l link) area() area    { return wide(l.line, l.line+1) }               // a related ticket's line
func (t itarget) area() area { return area{t.x0, t.line, t.x1, t.line + 1} } // an Insights item

// zonesAt yields the zones under x, y, in their order: the first one decides, unless the
// caller skips it.
func zonesAt[Z zone](zs []Z, x, y int) iter.Seq[Z] {
	return func(yield func(Z) bool) {
		for _, z := range zs {
			if z.area().has(x, y) && !yield(z) {
				return
			}
		}
	}
}
