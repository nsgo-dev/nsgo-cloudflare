package main

import (
	"maps"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// marks are what the user pinned and had open lately, by the login's key and the account's ID. Those of a login that the keychain does not have, and the demo's, last until the app quits.
type marks struct {
	*state
	all    *core.Signal[map[string]map[string]console.Marks]
	stored *core.Persisted[map[string]map[string]console.Marks]
}

func newMarks(app *core.Scope, s *state) *marks {
	stored := core.NewPersisted(app, "marks", map[string]map[string]console.Marks{}, core.PersistOptions{})
	return &marks{state: s, all: core.NewSignalFunc(app, stored.GetUntracked(), nil), stored: stored}
}

// Marks implements console.Keeper.
func (m *marks) Marks(account string) console.Marks { return m.all.Get()[m.using()][account] }

// Keep implements console.Keeper.
func (m *marks) Keep(account string, now console.Marks) {
	if m.session.GetUntracked() == nil {
		return
	}
	key := core.Untracked(m.app, m.using)
	m.edit(func(all map[string]map[string]console.Marks) {
		of := maps.Clone(all[key])
		if of == nil {
			of = map[string]console.Marks{}
		}
		of[account] = now
		all[key] = of
	})
}

// edit changes the marks, less those of logins that are gone, and stores what may be.
func (m *marks) edit(change func(map[string]map[string]console.Marks)) {
	all := maps.Clone(m.all.GetUntracked())
	if all == nil {
		all = map[string]map[string]console.Marks{}
	}
	change(all)
	l := m.logins.GetUntracked()
	maps.DeleteFunc(all, func(key string, _ map[string]console.Marks) bool { return key != "" && l.index(key) < 0 })
	m.all.Set(all)
	kept := maps.Clone(all)
	maps.DeleteFunc(kept, func(key string, _ map[string]console.Marks) bool { return key == "" || l.All[l.index(key)].passing })
	// A full disk costs the user a pin, not what they are doing.
	_ = m.stored.Set(kept)
}

// follow forgets the marks of logins that are gone.
func (m *marks) follow() { m.edit(func(map[string]map[string]console.Marks) {}) }

// inherit gives the marks of the login from to the one that takes its place.
func (m *marks) inherit(from, to string) {
	m.edit(func(all map[string]map[string]console.Marks) {
		of := maps.Clone(all[from])
		if of == nil {
			return
		}
		// What was opened with the new one already is the least of it.
		for account, now := range all[to] {
			if len(now.Pinned) > 0 || len(of[account].Pinned)+len(of[account].Recent) == 0 {
				of[account] = now
			}
		}
		all[to] = of
	})
}
