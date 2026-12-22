package monitor

import (
	"context"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
)

// The monitor's upgrade: not yet, running, done (the newer release is installed; this monitor
// is still the old one).
const (
	upIdle = iota
	upRunning
	upDone
)

type upgradeDoneMsg struct {
	out string
	err error
}

// upMinGap is how long after the first U the second may come at the earliest: a double click
// on the button, or a key held down, does not upgrade.
const upMinGap = 400 * time.Millisecond

// upgradeKey handles U while a newer release is known (upAt: when the U before it came, if it
// asked): without Options.Upgrade it says how to upgrade; else the first U asks for a second,
// which runs the upgrade in the background.
func (m *model) upgradeKey(upAt time.Time) tea.Cmd {
	since := m.o.now().Sub(upAt)
	armed := !upAt.IsZero() && since < quitWindow
	switch {
	case armed && since < upMinGap: // too soon to be meant: still asking
		m.chrome.upAt = upAt
	case m.o.Upgrade == nil:
		m.flash(sWarn.Render("gtix "+m.chrome.newer+" is available") + sDim.Render(" · quit and run: gtix upgrade"))
	case m.chrome.upState == upRunning:
		m.flash(sDim.Render("upgrading gtix to " + m.chrome.newer + "…"))
	case !armed:
		m.chrome.upAt = m.o.now()
		m.flash(sWarn.Render("U again: upgrade gtix to "+m.chrome.newer) + sDim.Render(" (gtix upgrade; any other key: not now)"))
	default:
		m.chrome.upState = upRunning
		m.flash(sDim.Render("upgrading gtix to " + m.chrome.newer + "…"))
		run := m.o.Upgrade
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
			defer cancel()
			out, err := run(ctx)
			return upgradeDoneMsg{out: out, err: err}
		}
	}
	return nil
}

// upgraded shows how the upgrade went: done, the button goes (restarting the monitor starts the
// new gtix); failed, a popup says why and U can try again.
func (m *model) upgraded(msg upgradeDoneMsg) {
	if msg.err != nil {
		m.chrome.upState = upIdle
		m.popup(sBad, "gtix upgrade failed", strings.Split(msg.err.Error(), "\n"))
		return
	}
	if !strings.HasPrefix(msg.out, "gtix upgraded") { // nothing to do after all: what gtix upgrade said
		m.chrome.upState = upIdle
		m.flash(sDim.Render(firstLine(msg.out)))
		return
	}
	to := m.chrome.newer
	m.chrome.upState, m.chrome.newer = upDone, ""
	m.flash(sOK.Render("gtix "+to+" installed") + sDim.Render(" · quit and start gtix monitor again to use it · "+firstLine(msg.out)))
}
