package ticket

// DependsOn reports whether from depends on to, directly or through other tickets of ts.
// Adding the dependency to -> from would then make a cycle.
func DependsOn(ts []*Ticket, from, to string) bool {
	byID := map[string]*Ticket{}
	for _, t := range ts {
		byID[t.ID] = t
	}
	seen := map[string]bool{}
	stack := []string{from}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if n == to {
			return true
		}
		if seen[n] || byID[n] == nil {
			continue
		}
		seen[n] = true
		stack = append(stack, byID[n].Deps...)
	}
	return false
}

// ParentCycle reports whether parent is id itself or one of its descendants, so that it
// cannot become the parent of id. get looks a ticket up, nil when there is none; the walk
// up stops there, and after 10000 steps on a cycle that is there already.
func ParentCycle(id, parent string, get func(id string) *Ticket) bool {
	for p, n := parent, 0; p != "" && n < 10000; n++ {
		if p == id {
			return true
		}
		t := get(p)
		if t == nil {
			return false
		}
		p = t.Parent
	}
	return false
}
