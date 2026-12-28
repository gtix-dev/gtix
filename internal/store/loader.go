package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"gtix.dev/internal/ticket"
)

// Snapshot is the whole store at one moment.
type Snapshot struct {
	Tickets []*ticket.Ticket
	Logs    map[string][]ticket.Entry
	Errors  []string // files that could not be parsed
}

// LastActivity maps each ticket to the time of its newest log entry or update; for work in
// progress, to its assignee's last entry. A rename is no activity: gtix ids short renames every
// ticket at once, finished and forgotten ones too.
func (sn *Snapshot) LastActivity() map[string]time.Time {
	m := make(map[string]time.Time, len(sn.Tickets))
	for _, t := range sn.Tickets {
		m[t.ID] = t.Updated
		for _, e := range slices.Backward(sn.Logs[t.ID]) {
			if !isAnyRename(e) {
				if e.TS.After(m[t.ID]) {
					m[t.ID] = e.TS
				}
				break
			}
		}
		if t.Status != ticket.InProgress || t.Assignee == "" {
			continue
		}
		// Work in progress is as fresh as its assignee's last entry (or the start): edits by
		// others (re-parenting, labels) do not show that anyone still works on it.
		var own time.Time
		for _, e := range sn.Logs[t.ID] {
			if (e.Actor == t.Assignee || e.To == ticket.InProgress) && !isAnyRename(e) && e.TS.After(own) {
				own = e.TS
			}
		}
		if !own.IsZero() {
			m[t.ID] = own
		}
	}
	return m
}

// Recent returns the newest n log entries across all tickets, newest first.
func (sn *Snapshot) Recent(n int) []ticket.Entry {
	ids := make([]string, 0, len(sn.Logs))
	for id := range sn.Logs {
		ids = append(ids, id)
	}
	slices.Sort(ids) // map order is random: fix it so equal timestamps keep their order
	var all []ticket.Entry
	for _, id := range ids {
		all = append(all, sn.Logs[id]...)
	}
	slices.SortStableFunc(all, func(a, b ticket.Entry) int { return b.TS.Compare(a.TS) })
	return all[:min(n, len(all))]
}

// Loader reads snapshots, re-parsing only files whose size or mtime changed.
type Loader struct {
	S     *Store
	cache map[string]cached
}

type cached struct {
	mod  time.Time
	size int64
	t    *ticket.Ticket
	log  []ticket.Entry
	err  error
	warn string // the file loaded, with a problem worth showing
}

// Load reads the current snapshot.
func (l *Loader) Load() (*Snapshot, error) {
	entries, err := os.ReadDir(l.S.ticketsDir())
	if err != nil {
		return nil, err
	}
	next := make(map[string]cached, len(entries))
	sn := &Snapshot{Logs: map[string][]ticket.Entry{}}
	for _, e := range entries {
		name := e.Name()
		isTicket, isLog := strings.HasSuffix(name, ".md"), strings.HasSuffix(name, ".jsonl")
		if !isTicket && !isLog {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue // removed while listing
		}
		c, ok := l.cache[name]
		if !ok || !c.mod.Equal(info.ModTime()) || c.size != info.Size() {
			c = cached{mod: info.ModTime(), size: info.Size()}
			max := int64(maxLogSize)
			if isTicket {
				max = maxTicketSize
			}
			data, err := readRegular(filepath.Join(l.S.ticketsDir(), name), max)
			stem := strings.TrimSuffix(strings.TrimSuffix(name, ".md"), ".jsonl")
			switch {
			case err != nil:
				c.err = err
			case ticket.ValidateID(stem) != nil:
				c.err = errors.New("not a valid ticket file name")
			case isTicket:
				if c.t, c.err = ticket.Parse(data); c.err == nil {
					c.err = checkID(c.t, stem)
				}
			default:
				var bad int
				if c.log, bad = parseLog(data); bad > 0 {
					c.warn = fmt.Sprintf("%s: %d unreadable log line(s) skipped", name, bad)
				}
			}
		}
		next[name] = c
		switch {
		case c.err != nil:
			sn.Errors = append(sn.Errors, ticket.Clean(fmt.Sprintf("%s: %v", name, c.err), false))
		case isTicket:
			sn.Tickets = append(sn.Tickets, c.t)
		default:
			sn.Logs[strings.TrimSuffix(name, ".jsonl")] = c.log
			if c.warn != "" {
				sn.Errors = append(sn.Errors, ticket.Clean(c.warn, false))
			}
		}
	}
	l.cache = next
	have := make(map[string]bool, len(sn.Tickets))
	for _, t := range sn.Tickets {
		have[t.ID] = true
	}
	for id := range sn.Logs {
		if !have[id] && ticket.ValidateID(id) == nil {
			if _, err := os.Lstat(l.S.path(id, ".md")); errors.Is(err, fs.ErrNotExist) {
				sn.Errors = append(sn.Errors, id+".jsonl: a log without its ticket (renamed or deleted in another clone?)")
			}
		}
	}
	slices.Sort(sn.Errors)
	return sn, nil
}
