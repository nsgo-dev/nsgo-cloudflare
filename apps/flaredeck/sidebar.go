package main

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// arrangement is how the user has the sidebar: the services' IDs in their order, and those left out of it.
type arrangement struct {
	Order  []string `json:"order,omitempty"`
	Hidden []string `json:"hidden,omitempty"`
}

// section is neighbours in the sidebar under one heading, which move within it and with it.
type section struct {
	title    string
	services []console.Service
}

// sections are all in the user's order. A service the order does not know, as one that a newer version brought, stands beside its neighbour in all.
func (a arrangement) sections(cx *core.Scope, all []console.Service) []section {
	var sections []section
	for _, v := range all {
		title := v.Section(cx)
		if len(sections) == 0 || sections[len(sections)-1].title != title {
			sections = append(sections, section{title: title})
		}
		last := &sections[len(sections)-1]
		last.services = append(last.services, v)
	}
	// place is that of a service or, for one the order does not know, of its neighbour, and first of a section's title that of its first service.
	place, first, before := map[string]int{}, map[string]int{}, -1
	for _, s := range sections {
		for _, v := range slices.Backward(s.services) {
			if i := slices.Index(a.Order, v.ID); i >= 0 {
				before = i
			}
		}
		for _, v := range s.services {
			if i := slices.Index(a.Order, v.ID); i >= 0 {
				before = i
			}
			place[v.ID] = before
		}
		slices.SortStableFunc(s.services, func(x, y console.Service) int { return place[x.ID] - place[y.ID] })
		before = place[s.services[0].ID]
		first[s.title] = before
	}
	slices.SortStableFunc(sections, func(x, y section) int { return first[x.title] - first[y.title] })
	return sections
}

func orderOf(sections []section) []string {
	var order []string
	for _, s := range sections {
		for _, v := range s.services {
			order = append(order, v.ID)
		}
	}
	return order
}

// firstPage is where the console opens: at the service that the user chose for it, which chosen says, else at the last place, else at the first service of the sidebar.
func (s *state) firstPage(last console.Place) (first console.Place, chosen bool) {
	shown := core.Untracked(s.app, func() []string {
		return slices.DeleteFunc(orderOf(s.sidebar.Get().sections(s.app, s.all)), func(id string) bool { return !s.has(id) })
	})
	if len(shown) == 0 {
		// The only ones shown are gone from this version.
		s.sidebar.Set(arrangement{})
		shown = orderOf(core.Untracked(s.app, func() []section { return arrangement{}.sections(s.app, s.all) }))
	}
	start := s.start.GetUntracked()
	switch {
	case slices.Contains(shown, start):
		return console.Place{Service: start}, true
	case !slices.Contains(shown, last.Service):
		return console.Place{Service: shown[0]}, false
	}
	return last, false
}

// services are those of the sidebar. One that the user leaves out stays while it is in front, with what its pages hold, and goes once another is.
func (w *window) services() []console.Service {
	a := w.sidebar.Get()
	var shown []console.Service
	for _, section := range a.sections(w.app, w.all) {
		for _, v := range section.services {
			if !slices.Contains(a.Hidden, v.ID) || v.ID == w.place.Get().Service {
				shown = append(shown, v)
			}
		}
	}
	return shown
}

// has reports whether the user has the service id in the sidebar.
func (s *state) has(id string) bool { return s.sidebar.Get().has(id) }

func (a arrangement) has(id string) bool { return !slices.Contains(a.Hidden, id) }

// include has the service id in the sidebar or leaves it out.
func (s *state) include(id string, on bool) {
	a := s.sidebar.GetUntracked()
	a.Hidden = slices.DeleteFunc(slices.Clone(a.Hidden), func(h string) bool { return h == id })
	if !on {
		a.Hidden = append(a.Hidden, id)
		if s.start.GetUntracked() == id {
			s.start.Set("")
		}
	}
	s.sidebar.Set(a)
}

// move has work change the order of the sidebar's sections.
func (s *state) move(work func(sections []section)) {
	a := s.sidebar.GetUntracked()
	sections := core.Untracked(s.app, func() []section { return a.sections(s.app, s.all) })
	work(sections)
	a.Order = orderOf(sections)
	s.sidebar.Set(a)
}

func (s *state) moveSection(title string, by int) {
	s.move(func(sections []section) {
		i := slices.IndexFunc(sections, func(x section) bool { return x.title == title })
		if j := i + by; i >= 0 && j >= 0 && j < len(sections) {
			sections[i], sections[j] = sections[j], sections[i]
		}
	})
}

// moveService moves the service id within its section.
func (s *state) moveService(id string, by int) {
	s.move(func(sections []section) {
		for _, section := range sections {
			i := slices.IndexFunc(section.services, func(v console.Service) bool { return v.ID == id })
			if j := i + by; i >= 0 && j >= 0 && j < len(section.services) {
				section.services[i], section.services[j] = section.services[j], section.services[i]
			}
		}
	})
}

// sidebarSettings are the services by their sections, each with a switch and with what moves it.
func (s *state) sidebarSettings(cx *core.Scope, inset core.Edges) core.Node {
	sections := func() []section { return s.sidebar.Get().sections(cx, s.all) }
	// top is how many sections have no heading, as Home has none: under another's heading they would seem to be part of it, so they stay first.
	top := func() int { return len(slices.DeleteFunc(sections(), func(x section) bool { return x.title != "" })) }
	row := core.Style{Gap: 4, MinHeight: core.Pt(40), AlignItems: core.AlignCenter}
	return core.VStack(core.Style{Gap: 12, Padding: inset},
		core.Each(sections, func(x section) string { return x.title }, func(cx *core.Scope, at func() section, index func() int) core.Node {
			title := core.Untracked(cx, at).title
			services := func() []console.Service { return at().services }
			var heading core.Node
			if title != "" {
				heading = core.HStack(row.Merge(core.Style{Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}),
					core.Text{Content: title, Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium, FlexGrow: 1, FlexShrink: core.Shrink(1)})},
					movers(cx, title, func() int { return index() - top() }, func() int { return len(sections()) - top() }, func(by int) { s.moveSection(title, by) }))
			}
			return core.VStack(core.Style{}, heading,
				core.Each(services, func(v console.Service) string { return v.ID }, func(cx *core.Scope, at func() console.Service, index func() int) core.Node {
					v := core.Untracked(cx, at)
					title := v.Title(cx)
					only := func() bool {
						return s.has(v.ID) && !slices.ContainsFunc(s.all, func(o console.Service) bool { return o.ID != v.ID && s.has(o.ID) })
					}
					return core.HStack(row,
						core.Icon{SVGFunc: v.Icon, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), FlexShrink: core.NoShrink, Color: core.ColorTextMuted}},
						core.Text{Content: title, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorText, FlexGrow: 1, FlexShrink: core.Shrink(1), Margin: core.Edges{Left: 6}})},
						movers(cx, title, index, func() int { return len(services()) }, func(by int) { s.moveService(v.ID, by) }),
						core.View{Style: core.Style{FlexShrink: core.NoShrink, Margin: core.Edges{Left: 8}}, Children: []core.Node{
							ui.Switch{Checked: func() bool { return s.has(v.ID) }, OnChange: func(on bool) { s.include(v.ID, on) }, Disabled: only, Label: title, TestID: "show-" + v.ID}}})
				}))
		}))
}

// movers are the buttons that move what is called name, at index of count, up and down.
func movers(cx *core.Scope, name string, index, count func() int, move func(by int)) core.Node {
	return core.Group{
		ui.IconButton{Icon: lucide.ChevronUp, Label: locales.MoveUp(cx, name), Size: 32, Disabled: func() bool { return index() == 0 }, OnPress: func() { move(-1) }},
		ui.IconButton{Icon: lucide.ChevronDown, Label: locales.MoveDown(cx, name), Size: 32, Disabled: func() bool { return index() == count()-1 }, OnPress: func() { move(1) }},
	}
}
