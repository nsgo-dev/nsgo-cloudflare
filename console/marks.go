package console

import (
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// Mark is something of an account that the user pinned or had open lately.
type Mark struct {
	Place
	// Name is what the user calls it.
	Name string `json:"name"`
}

// Marks are what an account has of them, in the order they show in.
type Marks struct {
	Pinned []Mark `json:"pinned,omitempty"`
	Recent []Mark `json:"recent,omitempty"`
}

// Keeper keeps each account's Marks for a View, such as in local storage. They are names and IDs, no secrets, but still the user's: forget them with the sign-in. Marks is called where the console shows them, which follow the signals it reads.
type Keeper interface {
	Marks(account string) Marks
	Keep(account string, m Marks)
}

// recent is how many of what was open lately stay, and aside how many of those the sidebar has room for.
const recent, aside = 8, 3

// opened has what is open among the recent ones, under the name it has now.
func (m Marks) opened(one Mark) Marks {
	// A website's pages are close enough to each other.
	one.Page = ""
	before := slices.DeleteFunc(slices.Clone(m.Recent), func(o Mark) bool { return o.Place == one.Place })
	m.Recent = append([]Mark{one}, before[:min(len(before), recent-1)]...)
	m.Pinned = slices.Clone(m.Pinned)
	for i := range m.Pinned {
		if p := &m.Pinned[i]; p.Service == one.Service && p.Item == one.Item {
			p.Name = one.Name
		}
	}
	return m
}

// lost leaves out all of an item, which is gone.
func (m Marks) lost(p Place) Marks {
	here := func(o Mark) bool { return o.Service == p.Service && o.Item == p.Item }
	return Marks{Pinned: slices.DeleteFunc(slices.Clone(m.Pinned), here), Recent: slices.DeleteFunc(slices.Clone(m.Recent), here)}
}

func (m Marks) pins(p Place) bool {
	return slices.ContainsFunc(m.Pinned, func(o Mark) bool { return o.Place == p })
}

// others are the recent ones that are not pinned.
func (m Marks) others() []Mark {
	return slices.DeleteFunc(slices.Clone(m.Recent), func(o Mark) bool { return m.pins(o.Place) })
}

func (m Marks) same(o Marks) bool {
	return slices.Equal(m.Pinned, o.Pinned) && slices.Equal(m.Recent, o.Recent)
}

// marker is what the console does with the marks of the account that shows, nothing without a Keeper.
type marker struct {
	cx      *core.Scope
	keeper  Keeper
	account func() string
	place   func() Place
	// name is what the open item is called.
	name string
}

func (m *marker) marks() Marks {
	if m.keeper == nil {
		return Marks{}
	}
	return m.keeper.Marks(m.account())
}

func (m *marker) change(change func(Marks) Marks) {
	if m.keeper == nil {
		return
	}
	if before := m.marks(); !change(before).same(before) {
		m.keeper.Keep(m.account(), change(before))
	}
}

// pin is what the menus of pages have for the place that shows.
func (m *marker) pin() *kit.Pin {
	return &kit.Pin{Can: func() bool { return m.place().Item != "" }, On: func() bool { return m.marks().pins(m.place()) }, Toggle: func() {
		at := m.place()
		m.change(func(all Marks) Marks {
			if all.pins(at) {
				all.Pinned = slices.DeleteFunc(slices.Clone(all.Pinned), func(o Mark) bool { return o.Place == at })
				return all
			}
			all.Pinned = append(slices.Clone(all.Pinned), Mark{Place: at, Name: m.name})
			return all
		})
	}}
}

// title is what a mark is called where several services' stand together.
func title(cx *core.Scope, s Service, m Mark) string {
	for _, p := range s.pages {
		if p.ID == m.Page {
			return m.Name + " · " + p.Title(cx)
		}
	}
	return m.Name
}

// titles give what the marks of all are called. One whose name another has too says which service it is of, which its icon tells only the eye.
func titles(cx *core.Scope, all []marked) func(marked) string {
	n := map[string]int{}
	for _, m := range all {
		n[title(cx, m.service, m.Mark)]++
	}
	return func(m marked) string {
		name := title(cx, m.service, m.Mark)
		if n[name] > 1 {
			name += " · " + m.service.Title(cx)
		}
		return name
	}
}

// marked is a mark with the service it is of.
type marked struct {
	Mark
	service Service
}

// known are the marks whose service the console shows.
func known(services []Service, marks []Mark) []marked {
	var all []marked
	for _, m := range marks {
		if i := slices.IndexFunc(services, func(s Service) bool { return s.ID == m.Service }); i >= 0 {
			all = append(all, marked{m, services[i]})
		}
	}
	return all
}

// Titled are the marks whose service is among services, each under the title that the sidebar has for it: for an app that shows them outside the console.
func Titled(cx *core.Scope, services []Service, marks []Mark) []Mark {
	found := known(services, marks)
	called := titles(cx, found)
	var all []Mark
	for _, m := range found {
		all = append(all, Mark{Place: m.Place, Name: called(m)})
	}
	return all
}

// visit keeps what is open among the recent ones, and lose forgets what is gone.
func (m *marker) visit(one Mark) {
	m.name = one.Name
	m.quietly(func(all Marks) Marks { return all.opened(one) })
}

func (m *marker) lose(p Place) { m.quietly(func(all Marks) Marks { return all.lost(p) }) }

// quietly changes the marks for a computation that is not to run again for them.
func (m *marker) quietly(change func(Marks) Marks) {
	m.cx.Untrack(func() { m.change(change) })
}

// markPrefix is what the sidebar has a mark's place after, where a service has its ID.
const markPrefix = "\n"

func (m *marker) placeOf(id string) (Place, bool) {
	id, ok := strings.CutPrefix(id, markPrefix)
	if !ok {
		return Place{}, false
	}
	return placeOf(id), true
}

// sections are the marks in the sidebar.
func (m *marker) sections(cx *core.Scope, services []Service) []ui.SidebarSection {
	var sections []ui.SidebarSection
	marks := m.marks()
	pinned, lately := known(services, marks.Pinned), known(services, marks.others())
	lately = lately[:min(len(lately), aside)]
	called := titles(cx, slices.Concat(pinned, lately))
	add := func(heading, id string, marks []marked) {
		if len(marks) == 0 {
			return
		}
		s := ui.SidebarSection{Title: heading}
		for i, one := range marks {
			s.Items = append(s.Items, ui.SidebarItem{ID: markPrefix + one.id(), Text: called(one), Icon: one.service.Icon, TestID: id + "-" + strconv.Itoa(i)})
		}
		sections = append(sections, s)
	}
	add(locales.Pinned(cx), "pinned", pinned)
	add(locales.Recent(cx), "recent", lately)
	return sections
}
