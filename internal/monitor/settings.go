package monitor

import (
	"fmt"
	"slices"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"

	"gtix.dev/internal/ticket"
)

// DefaultHideFinishedScopes is how long a finished scope stays in the Scopes panel after its
// last activity, unless a setting says otherwise.
const DefaultHideFinishedScopes = 24 * time.Hour

// setting is one option of the Settings screen: it applies at once, and Options.Save keeps
// it for the next start (git config gtix.monitor.<key>).
type setting struct {
	key, label, hint string
	values           []string // the choices, in order: enter or → takes the next one
	get              func(o *Options) string
	set              func(o *Options, v string) error // also a value read from git config
	// store: kept on the ticket branch for every clone, not in git config; a gtix command
	// changes it (storeChange), its value is the store's (current)
	store bool
}

var settings = []setting{
	{key: "hideFinishedScopes", label: "Hide finished scopes after",
		hint:   "a scope whose tickets are all closed leaves the Scopes panel this long after its last activity; / there still finds it",
		values: []string{"never", "1h", "1d", "7d", "30d"},
		get:    func(o *Options) string { return formatSpan(o.HideFinishedScopes, "never") },
		set:    func(o *Options, v string) error { return setSpan(&o.HideFinishedScopes, v, true) }},
	{key: "stale", label: "Stale after",
		hint:   "in-progress tickets without activity for longer are warned (--stale)",
		values: []string{"1d", "3d", "7d", "14d"},
		get:    func(o *Options) string { return formatSpan(o.Stale, "never") },
		set:    func(o *Options, v string) error { return setSpan(&o.Stale, v, false) }},
	{key: "sync", label: "Sync every",
		hint:   "also sync with origin this often; s syncs at once (--sync)",
		values: []string{"off", "1m", "5m", "15m"},
		get:    func(o *Options) string { return formatSpan(o.SyncEvery, "off") },
		set:    func(o *Options, v string) error { return setSpan(&o.SyncEvery, v, true) }},
	{key: "layout", label: "Layout at start",
		hint:   "auto: tabs on a small screen, the dashboard on a big one; v switches",
		values: []string{"auto", "tabs", "dashboard"},
		get: func(o *Options) string {
			if o.Layout == "" {
				return "auto"
			}
			return o.Layout
		},
		set: func(o *Options, v string) error {
			if !slices.Contains([]string{"auto", "tabs", "dashboard"}, v) {
				return fmt.Errorf("layout %q: auto, tabs or dashboard", v)
			}
			o.Layout = v
			return nil
		}},
	{key: "updateCheck", label: "Update check",
		hint:   "once a day, in the background, ask for a newer gtix release (⬆ in the footer); U U asks at once either way",
		values: []string{"on", "off"},
		get: func(o *Options) string {
			if o.NoUpdateCheck {
				return "off"
			}
			return "on"
		},
		set: func(o *Options, v string) error {
			on, err := onOff("updateCheck", v)
			if err == nil { // a bad value is skipped, as everywhere: the check stays on
				o.NoUpdateCheck = !on
			}
			return err
		}},
	{key: "squash", label: "Squash on sync",
		hint:   "sync pushes the changes not on origin yet as one commit naming each; off pushes a commit per change (every gtix sync)",
		values: []string{"on", "off"},
		get: func(o *Options) string {
			if o.NoSquash {
				return "off"
			}
			return "on"
		},
		set: func(o *Options, v string) error {
			on, err := onOff("squash", v)
			if err == nil { // a bad value is skipped, as in sync: squashing stays on
				o.NoSquash = !on
			}
			return err
		}},
	{key: "shortIDs", label: "Short ids (this store)", store: true,
		hint:   "on: new ids get 4 hex digits (more as the store grows), and switching on shortens the ids of every ticket here (old ids keep working; other clones need this gtix version to sync); off: new ids are long again, nothing renamed back (gtix ids)",
		values: []string{"off", "on"}},
	{key: "invertScroll", label: "Invert scroll",
		hint:   "flip the wheel and swipe direction (--invert-scroll)",
		values: []string{"off", "on"},
		get: func(o *Options) string {
			if o.InvertScroll {
				return "on"
			}
			return "off"
		},
		set: func(o *Options, v string) (err error) {
			o.InvertScroll, err = onOff("invertScroll", v)
			return err
		}},
}

// onOff reads a switch as git config writes booleans; a bad value is an error (and false).
func onOff(key, v string) (bool, error) {
	switch strings.ToLower(v) {
	case "on", "true", "yes", "1":
		return true, nil
	case "off", "false", "no", "0":
		return false, nil
	}
	return false, fmt.Errorf("%s %q: on or off", key, v)
}

// ConfigName is the git config name a setting is kept under: gtix.monitor.<key>, but the
// settings every gtix command reads are gtix.<key>: the update check and squashing on sync.
func ConfigName(key string) string {
	if Shared(key) {
		return "gtix." + key
	}
	return "gtix.monitor." + key
}

// Shared tells the settings every gtix command reads (gtix.<key>, git booleans) from the
// monitor's own.
func Shared(key string) bool { return key == "updateCheck" || key == "squash" }

// ApplySettings sets o from saved settings: get returns the value of a key (without
// gtix.monitor.) if one is set; keys keep reports the ones that keep o's value (a flag was
// given). A bad value is skipped and named in the error, the others still apply.
func ApplySettings(o *Options, get func(key string) (string, bool), keep func(key string) bool) error {
	var bad []string
	for _, s := range settings {
		if s.store {
			continue
		}
		v, ok := get(s.key)
		if !ok || keep(s.key) {
			continue
		}
		if err := s.set(o, strings.TrimSpace(v)); err != nil {
			bad = append(bad, ConfigName(s.key)+": "+err.Error())
		}
	}
	if len(bad) > 0 {
		return fmt.Errorf("%s", strings.Join(bad, "; "))
	}
	return nil
}

// SettingKeys are the names of the settings, as git config keys under gtix.monitor.
func SettingKeys() []string {
	var keys []string
	for _, s := range settings {
		if !s.store {
			keys = append(keys, s.key)
		}
	}
	return keys
}

// setSpan parses a duration with days (1d), or never/off/0 where zero is allowed.
func setSpan(to *time.Duration, v string, zero bool) error {
	switch strings.ToLower(v) {
	case "never", "off", "0":
		if !zero {
			return fmt.Errorf("%q: a duration is needed (e.g. 3d)", v)
		}
		*to = 0
		return nil
	}
	d, err := ticket.ParseSpan(v)
	if err != nil {
		return err
	}
	*to = d
	return nil
}

// formatSpan writes a duration as setSpan reads it, in its largest whole unit.
func formatSpan(d time.Duration, zero string) string {
	switch {
	case d <= 0:
		return zero
	case d%(24*time.Hour) == 0:
		return fmt.Sprintf("%dd", d/(24*time.Hour))
	case d%time.Hour == 0:
		return fmt.Sprintf("%dh", d/time.Hour)
	case d%time.Minute == 0:
		return fmt.Sprintf("%dm", d/time.Minute)
	}
	return d.String()
}

// settingsState is the Settings screen (",", or More ▾ → Settings).
type settingsState struct {
	on     bool
	sel    int
	off    int           // the first line of the list shown, when it is longer than the screen
	firsts []int         // the line each setting starts on
	zones  []settingZone // where the choices were drawn, for taps
}

// settingZone is a choice of a setting on screen; value "" is the label: the next value.
type settingZone struct {
	x0, x1, y, i int
	value        string
}

// choices are the setting's values, with the current one in its place among them by
// duration when it is none of them (a flag's, or git config's).
func (s setting) choices(cur string) []string {
	if slices.Contains(s.values, cur) {
		return s.values
	}
	var at time.Duration
	if setSpan(&at, cur, true) != nil {
		return append([]string{cur}, s.values...)
	}
	i := 0
	for i < len(s.values) {
		var d time.Duration
		if setSpan(&d, s.values[i], true) == nil && d > at {
			break
		}
		i++
	}
	return slices.Insert(slices.Clone(s.values), i, cur)
}

// layoutOf is the board's layout for a Layout setting.
func layoutOf(l string) int {
	switch l {
	case "tabs":
		return 1
	case "dashboard":
		return 2
	}
	return 0
}

// openSettings shows the Settings screen.
func (m *model) openSettings() {
	m.set.on = true
	m.ins.on, m.board.filtering, m.board.scopeTyping = false, false, false
	m.act.ask = nil // a question left unanswered (a tap on More): dropped, as esc would
}

// settingsKey handles a key on the Settings screen.
func (m *model) settingsKey(key string) tea.Cmd {
	switch key {
	case "j", "down", "tab":
		m.set.sel = min(len(settings)-1, m.set.sel+1)
	case "k", "up", "shift+tab":
		m.set.sel = max(0, m.set.sel-1)
	case "enter", " ", "l", "right":
		return m.choose(m.set.sel, 1, "")
	case "h", "left":
		return m.choose(m.set.sel, -1, "")
	case "?":
		m.chrome.help = true
	case ",":
		m.set.on = false
	default:
		if isBack(key) {
			m.set.on = false
		}
	}
	return nil
}

// settingsMouse: a tap on a choice takes it, on a label the next value.
func (m *model) settingsMouse(e tea.MouseMsg, wheel int) tea.Cmd {
	if wheel != 0 {
		m.set.sel = min(len(settings)-1, max(0, m.set.sel+wheel))
		return nil
	}
	for _, z := range m.set.zones {
		if e.Y == z.y && e.X >= z.x0 && e.X < z.x1 {
			m.set.sel = z.i
			return m.choose(z.i, 1, z.value)
		}
	}
	return nil
}

// choose sets setting i to value, or to the value step choices from the current one; it
// applies it now and saves it.
func (m *model) choose(i, step int, value string) tea.Cmd {
	s := settings[i]
	if value == m.current(s) {
		return nil // the value it has: a tap on it changes nothing
	}
	if value == "" {
		values := s.choices(m.current(s)) // with a value of a flag in its place
		j := slices.Index(values, m.current(s))
		value = values[(j+step+len(values))%len(values)]
	}
	if s.store {
		return m.storeChange(s, value)
	}
	if err := s.set(&m.o, value); err != nil {
		m.flash(sBad.Render(err.Error()))
		return nil
	}
	cmd := m.applied(s.key)
	switch {
	case m.o.Save == nil:
		m.flash(sOK.Render(s.label + ": " + value + " (this session)"))
	default:
		if err := m.o.Save(s.key, value); err != nil {
			m.flash(sWarn.Render(s.label + ": " + value + ", " + firstLine(err.Error())))
		} else {
			m.flash(sOK.Render(s.label + ": " + value + " · saved (git config --global " + ConfigName(s.key) + ")"))
		}
	}
	return cmd
}

// applied makes a setting just changed take effect.
func (m *model) applied(key string) tea.Cmd {
	switch key {
	case "hideFinishedScopes", "stale":
		m.reload()
	case "layout":
		m.board.layout, m.board.zoom = layoutOf(m.o.Layout), "" // as v
	case "sync": // a new timer; the one running is stale now
		m.sync.gen++
		if m.o.SyncEvery > 0 && !m.sync.running {
			gen := m.sync.gen
			return tea.Tick(m.o.SyncEvery, func(time.Time) tea.Msg { return syncTickMsg(gen) })
		}
	}
	return nil
}

// settingsView is the Settings screen: each setting with its choices, the current one marked.
func (m *model) settingsView() string {
	head := m.d.header(m.w, m.sync.shown)
	lines := []string{trunc(sTitle.Render("Settings")+sDim.Render(" · j k - move · enter → - next value · ← - previous · tap - choose · esc - back"), m.w), ""}
	y := lipgloss.Height(head) + 1 // the line the next one goes on (one per setting)
	m.set.zones, m.set.firsts = nil, make([]int, len(settings))
	labelW := 0
	for _, s := range settings {
		labelW = max(labelW, lipgloss.Width(s.label))
	}
	for i, s := range settings {
		mark := "  "
		if i == m.set.sel {
			mark = sTitle.Render("▶ ")
		}
		cur := m.current(s)
		values := s.choices(cur)
		width := 0
		for _, v := range values {
			width += lipgloss.Width(v) + 3
		}
		y++
		m.set.firsts[i] = len(lines)
		label := fmt.Sprintf("%-*s", labelW, s.label)
		line, x := mark+sBold.Render(label)+"  ", 2+labelW+2
		m.set.zones = append(m.set.zones, settingZone{x0: 0, x1: x, y: y, i: i})
		if x+width > m.w { // narrow: the choices on a line of their own
			lines = append(lines, trunc(line, m.w))
			y++
			line, x = "    ", 4
		}
		for _, v := range values {
			st := sDim
			if v == cur {
				st = sCursor.Bold(true)
			}
			w := lipgloss.Width(v) + 2
			m.set.zones = append(m.set.zones, settingZone{x0: x, x1: x + w, y: y, i: i, value: v})
			line += st.Render(" "+v+" ") + " "
			x += w + 1
		}
		lines = append(lines, trunc(line, m.w))
	}
	// the selected setting's hint, once, under the list
	lines = append(lines, "")
	for _, l := range wrapIndent(settings[m.set.sel].hint, m.w, "  ", "  ") {
		lines = append(lines, sDim.Render(l))
	}
	view := max(0, m.h-lipgloss.Height(head)-1)
	// the selected setting in view (and its hint, when there is room), the page scrolled to it
	top, bottom := m.set.firsts[m.set.sel], len(lines)
	if m.set.sel+1 < len(settings) && len(lines)-top > view {
		bottom = m.set.firsts[m.set.sel+1]
	}
	off := max(0, min(m.set.off, len(lines)-view))
	off = min(max(min(off, top), bottom-view), top) // the setting itself first, its hint if room
	m.set.off = min(max(0, off), len(lines))
	lines = lines[m.set.off:min(len(lines), m.set.off+view)]
	for len(lines) < view {
		lines = append(lines, "")
	}
	hy := lipgloss.Height(head)
	m.set.zones = slices.DeleteFunc(m.set.zones, func(z settingZone) bool { return z.y < hy+m.set.off || z.y >= hy+m.set.off+view })
	for i := range m.set.zones {
		m.set.zones[i].y -= m.set.off
	}
	body := strings.Join(lines, "\n")
	where := "changes apply now and are saved for every repository (git config --global gtix.monitor.*, gtix.updateCheck, gtix.squash); flags win"
	if m.o.Save == nil {
		where = "changes apply to this session"
	}
	where += "; Short ids is the store's, for every clone"
	foot := m.buttonBar(lipgloss.Height(head)+view, []footButton{keyButton("◀ back", tea.KeyMsg{Type: tea.KeyEsc}), keyButton("? help", runeKey('?'))}, m.tail(where))
	if m.act.ask != nil {
		foot = trunc(m.askLine(), m.w)
	}
	return head + "\n" + body + "\n" + foot
}

// current is a setting's value: the store's for a store setting.
func (m *model) current(s setting) string {
	if !s.store {
		return s.get(&m.o)
	}
	if m.d.at.Short {
		return "on"
	}
	return "off"
}

// storeChange changes a store setting by its gtix command: switching short ids on renames
// every ticket, so it asks first (enter confirms, esc cancels).
func (m *model) storeChange(s setting, value string) tea.Cmd {
	if m.o.Act == nil {
		m.flash(sBad.Render("this monitor cannot change the store"))
		return nil
	}
	if !m.d.at.Git || m.d.at.Repo == "" {
		m.flash(sBad.Render("short ids need a store gtix keeps in git"))
		return nil
	}
	if m.busy() {
		return nil
	}
	if value == "off" {
		return m.run(verbIDs, "long", []string{"ids", "long"})
	}
	m.act.ask = &ask{a: action{Transition: ticket.Transition{Name: string(verbIDs)}}, id: "short",
		args:    []string{"ids", "short", "--yes"},
		confirm: "short ids: syncs, shortens the ids of every ticket in this store (old ids keep working), syncs; other clones need this gtix version"}
	return nil
}
