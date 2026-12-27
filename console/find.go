package console

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/console/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// findShortcut opens the finder.
const findShortcut = "mod+k"

// finder is the dialog that opens anything of an account by its name: a service, a website, a page of one, and what the services have. It asks a service for its list once for each account, the first time it opens there, and not at all when the service's own view has read the list already.
type finder struct {
	view     View
	cx       *core.Scope
	account  func() session.Account
	accounts func() []session.Account
	// lead goes to a place of an account.
	lead  func(account string, place Place)
	open  *core.Signal[bool]
	query *core.Signal[string]
	lists *core.Signal[map[listed]list]
	marks *marker
}

// listed is whose list one is.
type listed struct{ account, service string }

// list is what a service has, or why that is not known.
type list struct {
	items   []kit.Item
	loading bool
	err     error
}

func newFinder(cx *core.Scope, v View, accounts func() []session.Account, account func() session.Account, lead func(string, Place), marks *marker) *finder {
	f := &finder{view: v, cx: cx, account: account, accounts: accounts, lead: lead, open: core.NewSignal(cx, false), query: core.NewSignal(cx, ""), lists: core.NewSignalFunc(cx, map[listed]list{}, nil), marks: marks}
	cx.OnKeyWith(findShortcut, core.KeyOptions{When: core.KeyAlways, YieldsToMenu: true, Title: func() string { return locales.Find(cx) }}, f.show)
	cx.Effect(func() {
		if f.open.Get() {
			f.load(f.account().ID, func(l list, known bool) bool { return !known })
		}
	})
	return f
}

func (f *finder) show() {
	f.query.Set("")
	f.open.Set(true)
}

// hear keeps what the view of service read of account.
func (f *finder) hear(account, service string, items []kit.Item) {
	f.put(listed{account, service}, list{items: items})
}

func (f *finder) put(of listed, l list) {
	lists := map[listed]list{}
	for k, v := range f.lists.GetUntracked() {
		lists[k] = v
	}
	lists[of] = l
	f.lists.Set(lists)
}

// load asks for the lists of account that wanted holds for.
func (f *finder) load(account string, wanted func(l list, known bool) bool) {
	var ctx context.Context
	f.cx.Run(func() { ctx = f.cx.Context() })
	for _, s := range core.Untracked(f.cx, f.view.ServicesFunc) {
		of := listed{account, s.ID}
		l, known := f.lists.GetUntracked()[of]
		if s.items == nil || !wanted(l, known) {
			continue
		}
		f.put(of, list{loading: true})
		go func() {
			items, err := s.items(ctx, f.view.Session, account)
			f.cx.Post(func() {
				// The view may have told meanwhile.
				if f.lists.GetUntracked()[of].loading {
					f.put(of, list{items: items, err: err})
				}
			})
		}()
	}
}

// id is what the dialog has a place by.
func (p Place) id() string { return p.Service + "\n" + p.Item + "\n" + p.Page }

func placeOf(id string) Place {
	parts := strings.SplitN(id, "\n", 3)
	return Place{Service: parts[0], Item: parts[1], Page: parts[2]}
}

// most is how many of a kind the dialog shows for a query: whoever does not find it among those types more.
const most = 40

// found is what the dialog offers for what is typed: the services alone while that is nothing.
func (f *finder) found() []base.CommandItem {
	query := strings.TrimSpace(f.query.Get())
	if account, place, ok := ParseDashboardURL(query); ok {
		return f.address(account, place)
	}
	var services, marks []base.CommandItem
	// A website has so many pages that they would keep what the other services have out of sight.
	var rest, last [][]base.CommandItem
	account := f.account().ID
	for i, s := range f.view.ServicesFunc() {
		name := s.Title(f.cx)
		var icon *core.SVG
		if s.Icon != nil {
			icon = s.Icon()
		}
		if query != "" && f.lists.Get()[listed{account, s.ID}].items == nil {
			// Its list may not be read before its view is, but what the user had open there can be found.
			all := f.marks.marks()
			for _, m := range known([]Service{s}, slices.Concat(all.Pinned, all.others())) {
				marks = append(marks, base.CommandItem{ID: m.id(), Label: title(f.cx, s, m.Mark), Icon: icon, Group: name, Keywords: []string{m.Item, name}})
			}
		}
		services = append(services, base.CommandItem{ID: Place{Service: s.ID}.id(), Label: name, Icon: icon, Group: locales.Services(f.cx), Shortcut: ServiceShortcut(i)})
		if query == "" {
			continue
		}
		var items, pages []base.CommandItem
		for _, item := range f.lists.Get()[listed{account, s.ID}].items {
			items = append(items, base.CommandItem{ID: Place{Service: s.ID, Item: item.ID}.id(), Label: item.Name, Icon: icon, Group: name, Keywords: []string{item.ID, name}})
			for _, p := range s.pages {
				page := p.Title(f.cx)
				pages = append(pages, base.CommandItem{ID: Place{Service: s.ID, Item: item.ID, Page: p.ID}.id(), Label: item.Name + " · " + page, Icon: p.Icon(), Group: locales.WebsitePages(f.cx)})
			}
		}
		rest, last = append(rest, items), append(last, pages)
	}
	if query == "" {
		all := f.marks.marks()
		pinned, lately := known(f.view.ServicesFunc(), all.Pinned), known(f.view.ServicesFunc(), all.others())
		called := titles(f.cx, slices.Concat(pinned, lately))
		for _, m := range pinned {
			marks = append(marks, mark(m, called(m), locales.Pinned(f.cx)))
		}
		for _, m := range lately {
			marks = append(marks, mark(m, called(m), locales.Recent(f.cx)))
		}
		return append(marks, services...)
	}
	all := base.FilterCommands(services, query)
	for _, part := range slices.Concat(rest, [][]base.CommandItem{marks}, last) {
		part = base.FilterCommands(part, query)
		all = append(all, part[:min(len(part), most)]...)
	}
	return all
}

func mark(m marked, name, group string) base.CommandItem {
	item := base.CommandItem{ID: m.id(), Label: name, Group: group}
	if m.service.Icon != nil {
		item.Icon = m.service.Icon()
	}
	return item
}

// address is what the dialog offers for a pasted address of Cloudflare's dashboard.
func (f *finder) address(account string, place Place) []base.CommandItem {
	item := base.CommandItem{ID: "address", Icon: lucide.Link(), Disabled: true}
	for _, s := range f.view.ServicesFunc() {
		if s.ID != place.Service {
			continue
		}
		name := s.Title(f.cx)
		if place.Item != "" {
			name = place.Item
		}
		// A row is read out by its label alone.
		item.Label, item.Disabled = locales.OpenAddress(f.cx, name), false
	}
	if item.Disabled {
		return nil
	}
	if account != "" {
		item.Disabled = true
		for _, a := range f.accounts() {
			item.Disabled = item.Disabled && a.ID != account
		}
		if item.Disabled {
			item.Label = locales.OtherAccount(f.cx)
		}
	}
	return []base.CommandItem{item}
}

func (f *finder) choose(id string) {
	f.open.Set(false)
	account, place := f.account().ID, Place{}
	if id == "address" {
		of, to, ok := ParseDashboardURL(f.query.GetUntracked())
		if !ok {
			return
		}
		if place = to; of != "" {
			account = of
		}
	} else {
		place = placeOf(id)
	}
	f.lead(account, place)
}

// Render implements core.Node.
func (f *finder) Render(cx *core.Scope) core.Node {
	kit.Covers(cx, f.open.Get)
	return ui.CommandDialog{Open: f.open.Get, OnOpenChange: func(open bool, _ base.Reason) { f.open.Set(open) }, TestID: "finder",
		Command: ui.Command{Items: f.found, NoFilter: true, OnQueryChange: f.query.Set, Label: locales.Find(cx), Placeholder: locales.FindPlaceholder(cx), SearchLabel: locales.Find(cx), Footer: core.Func(f.footer), TestID: "finder-command",
			OnSelect: func(id string) { core.Untracked(cx, func() bool { f.choose(id); return true }) }}}
}

// denied reports whether Cloudflare refused the list, which asking again does not change.
func (l list) denied() bool {
	kind := session.KindOf(l.err)
	return l.err != nil && (kind == session.KindForbidden || kind == session.KindSignedOut)
}

func (l list) failed() bool { return l.err != nil && !l.denied() }

// footer says which lists are still on their way, which Cloudflare refused, and which could not be read.
func (f *finder) footer(cx *core.Scope) core.Node {
	names := func(which func(list) bool) string {
		var names []string
		for _, s := range f.view.ServicesFunc() {
			if which(f.lists.Get()[listed{f.account().ID, s.ID}]) {
				names = append(names, s.Title(cx))
			}
		}
		return i18n.FormatList(cx.Env().Language(), names, i18n.Conjunction, i18n.ShortWidth)
	}
	loading := func() string { return names(func(l list) bool { return l.loading }) }
	denied, failed := func() string { return names(list.denied) }, func() string { return names(list.failed) }
	line := func(text func() string, id string, children ...core.Node) core.Node {
		return core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter, Padding: core.Symmetric(8, 18), Borders: core.Edges{Top: 1}, BorderColor: ui.ColorLine, FlexShrink: core.NoShrink},
			append([]core.Node{core.Text{ContentFunc: text, TestID: id, MaxLines: 2, LiveRegion: core.LiveRegionPolite, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})}}, children...)...)
	}
	return core.VStack(core.Style{FlexShrink: core.NoShrink},
		core.Show{When: func() bool { return loading() != "" }, Then: func(cx *core.Scope) core.Node {
			return line(func() string { return locales.FindLoading(cx, loading()) }, "finder-loading")
		}},
		core.Show{When: func() bool { return denied() != "" }, Then: func(cx *core.Scope) core.Node {
			return line(func() string { return locales.FindRefused(cx, denied()) }, "finder-refused")
		}},
		core.Show{When: func() bool { return failed() != "" }, Then: func(cx *core.Scope) core.Node {
			return line(func() string { return locales.FindFailed(cx, failed()) }, "finder-failed", ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonGhost, TestID: "finder-retry", OnPress: func() {
				f.load(core.Untracked(cx, f.account).ID, func(l list, _ bool) bool { return l.failed() })
			}})
		}})
}
