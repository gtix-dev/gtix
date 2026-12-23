package monitor

import "gtix.dev/internal/store"

// backend is what the monitor needs of the store: its tickets, how far it is from its
// remote, committing and syncing, and where it is (the header says it).
type backend interface {
	Load() (*store.Snapshot, error)
	Status() store.SyncStatus
	Commit() (int, error)
	Sync() (store.SyncResult, error)
	Place() storePlace
}

// storePlace is where the store is, as the header names it. Set when the store is opened.
type storePlace struct {
	Root, Repo, Branch, Central string
	Git                         bool
	Short                       bool // short ids are on (gtix ids)
}

// storeBackend is a store read through one loader, which keeps the files it parsed while
// they do not change.
type storeBackend struct {
	s *store.Store
	l *store.Loader
}

func newBackend(s *store.Store) *storeBackend { return &storeBackend{s: s, l: &store.Loader{S: s}} }

func (b *storeBackend) Load() (*store.Snapshot, error)  { return b.l.Load() }
func (b *storeBackend) Status() store.SyncStatus        { return b.s.Status() }
func (b *storeBackend) Commit() (int, error)            { return b.s.Commit() }
func (b *storeBackend) Sync() (store.SyncResult, error) { return b.s.Sync() }
func (b *storeBackend) Place() storePlace {
	return storePlace{Root: b.s.Root, Repo: b.s.Repo, Branch: b.s.Branch, Central: b.s.Central, Git: b.s.Git, Short: b.s.ShortIDs()}
}
