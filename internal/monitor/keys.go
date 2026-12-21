package monitor

// nav is what a navigation key does, the same on every screen. A screen handles its own
// keys first (b binds in Scopes, i goes back on Insights, enter opens), then these.
type nav int

const (
	navNone     nav = iota
	navDown         // j ↓: the next row, item or line
	navUp           // k ↑
	navHalfDown     // d ctrl+d: half a page
	navHalfUp       // u ctrl+u
	navPageDown     // f space pgdown: a page
	navPageUp       // b pgup
	navTop          // g home
	navEnd          // G end
	navNext         // tab l → ]: the next panel, box or section
	navPrev         // shift+tab h ← [
)

// navOf classifies a key; navNone for one that does not navigate.
func navOf(key string) nav {
	switch key {
	case "j", "down":
		return navDown
	case "k", "up":
		return navUp
	case "ctrl+d", "d":
		return navHalfDown
	case "ctrl+u", "u":
		return navHalfUp
	case "pgdown", "f", " ":
		return navPageDown
	case "pgup", "b":
		return navPageUp
	case "g", "home":
		return navTop
	case "G", "end":
		return navEnd
	case "tab", "l", "right", "]":
		return navNext
	case "shift+tab", "h", "left", "[":
		return navPrev
	}
	return navNone
}

// digit is the number 1..9 of a digit key, which picks a panel, box or section.
func digit(key string) (int, bool) {
	if len(key) == 1 && key[0] >= '1' && key[0] <= '9' {
		return int(key[0] - '0'), true
	}
	return 0, false
}

// isBack says the key goes one step back: esc, backspace, q.
func isBack(key string) bool { return key == "esc" || key == "backspace" || key == "q" }
