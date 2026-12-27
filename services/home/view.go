package home

import (
	"context"
	"slices"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/home/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View sums up an account on one page: the last day of its Workers and websites, and what needs a look. In a console its rows open what they are about. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Open, when set, is where the rows lead: to the service "workers", "zones", "tunnels" or "pages", and to its item, which that service's View takes as its Item, empty for all of them. A console sets it itself.
	Open func(service, item string)
	// Back, when set, puts a back button before the title.
	Back func()
}

// most is how many items a part names before it says how many more there are.
const most = 5

// Counted is how many websites have their numbers asked for, ten to a request.
const Counted = 50

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// item is a row under what a part sums up: something that needs a look, and why.
type item struct {
	id, name, detail, why string
	variant               ui.BadgeVariant
}

// summary is what a part shows once it is there.
type summary struct {
	line  string
	items []item
	// note is why a part of it is missing.
	note error
}

// part is what the page says of one service, which loads and fails on its own.
type part struct {
	service, title string
	icon           func() *core.SVG
	// get follows what the part has, false while it first loads.
	get     func() (summary, bool)
	err     func() error
	loading func() bool
	load    func()
	// again loads what a note is about.
	again func()
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	has := func(string) bool { return true }
	if lead := kit.LeadKey.Use(cx); lead != nil {
		has = lead.Has
		if v.Open == nil {
			v.Open = lead.To
		}
	}
	var parts []part
	add := func(p part, build func(p *part)) {
		if core.Untracked(cx, func() bool { return has(p.service) }) {
			build(&p)
			parts = append(parts, p)
		}
	}
	add(part{service: "workers", title: locales.Workers(cx), icon: lucide.Zap}, func(p *part) {
		load := resource(cx, p, func(ctx context.Context) (Load, error) { return client.Workers(ctx, v.AccountID) })
		p.get = func() (summary, bool) {
			l, ok := load.Get()
			return summary{line: day(cx, l.Total, locales.Errors), items: failing(cx, l, locales.Errors)}, ok
		}
	})
	add(part{service: "zones", title: locales.Websites(cx), icon: lucide.Globe}, func(p *part) { v.websites(cx, client, p) })
	add(part{service: "tunnels", title: locales.Tunnels(cx), icon: lucide.Cable}, func(p *part) {
		all := resource(cx, p, func(ctx context.Context) ([]Tunnel, error) { return client.Tunnels(ctx, v.AccountID) })
		p.get = func() (summary, bool) {
			l, ok := all.Get()
			s := summary{line: locales.TunnelsUp(cx)}
			for _, t := range l {
				if t.Troubled() {
					one := item{id: t.ID, name: t.Name, why: locales.Down(cx), variant: ui.BadgeDanger}
					if t.Status == string(tunnels.Degraded) {
						one.why, one.variant = locales.Degraded(cx), ui.BadgeWarn
					}
					s.items = append(s.items, one)
				}
			}
			if len(l) == 0 {
				s.line = locales.NoTunnels(cx)
			} else if n := len(s.items); n > 0 {
				s.line = locales.TunnelsDown(cx, n)
			}
			return s, ok
		}
	})
	add(part{service: "pages", title: locales.Pages(cx), icon: lucide.PanelsTopLeft}, func(p *part) {
		all := resource(cx, p, func(ctx context.Context) ([]Project, error) { return client.Projects(ctx, v.AccountID) })
		p.get = func() (summary, bool) {
			l, ok := all.Get()
			s := summary{line: locales.Deployed(cx)}
			for _, one := range l {
				if one.Failed {
					s.items = append(s.items, item{id: one.Name, name: one.Name, detail: kit.Ago(cx, one.Deployed), why: locales.Failed(cx), variant: ui.BadgeDanger})
				}
			}
			if len(l) == 0 {
				s.line = locales.NoProjects(cx)
			} else if n := len(s.items); n > 0 {
				s.line = locales.NotDeployed(cx, n)
			}
			return s, ok
		}
	})
	sections := make([]core.Node, len(parts))
	for i, p := range parts {
		sections[i] = v.section(cx, p)
	}
	loading := func() bool { return slices.ContainsFunc(parts, func(p part) bool { return p.loading() }) }
	return kit.Single(cx, kit.Page{Title: locales.Title(cx), Back: v.Back, TestID: "home", Body: kit.Scroll(sections...), Actions: []core.Node{kit.Refresh(cx, loading, func() {
		for _, p := range parts {
			p.load()
		}
	}), kit.DashboardMenu(cx, kit.DashHome.In(v.AccountID))}})
}

// resource loads what p has.
func resource[T any](cx *core.Scope, p *part, read func(ctx context.Context) (T, error)) *core.Resource[T] {
	r := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (T, error) { return read(ctx) })
	p.err, p.loading, p.load = failure(r), r.Loading, r.Refetch
	return r
}

// failure is why the last load of r failed, until it loads again.
func failure[T any](r *core.Resource[T]) func() error {
	return func() error {
		if r.State() != core.ResourceErrored {
			return nil
		}
		return r.Err()
	}
}

// websites have their list first, then the numbers of those that visitors reach through Cloudflare.
func (v View) websites(cx *core.Scope, client *Client, p *part) {
	all := resource(cx, p, func(ctx context.Context) ([]Website, error) { return client.Websites(ctx, v.AccountID) })
	active := func(l []Website) []Website {
		return slices.DeleteFunc(slices.Clone(l), func(w Website) bool { return !w.Active() })
	}
	traffic := core.NewResource(cx, func() ([]Website, bool) {
		l, ok := all.Get()
		l = active(l)
		return l[:min(len(l), Counted)], ok && len(l) > 0
	}, func(ctx context.Context, l []Website, _ core.ResourceInfo) (Load, error) {
		return client.Traffic(ctx, l)
	})
	p.again = traffic.Refetch
	listing := p.loading
	p.loading = func() bool { return listing() || traffic.Loading() }
	p.get = func() (summary, bool) {
		l, ok := all.Get()
		if len(l) == 0 {
			return summary{line: locales.NoWebsites(cx)}, ok
		}
		var s summary
		if n := len(active(l)); n > 0 {
			s.note = failure(traffic)()
			if load, ok := traffic.Get(); ok && s.note == nil {
				s.line, s.items = day(cx, load.Total, locales.ServerErrors), failing(cx, load, locales.ServerErrors)
				if n > Counted {
					s.line += " · " + locales.FirstOnly(cx, strconv.Itoa(Counted))
				}
			} else if s.note == nil {
				s.line = locales.Loading(cx)
			}
		}
		for _, w := range l {
			if !w.Active() {
				why, variant := status(cx, w)
				s.items = append(s.items, item{id: w.ID, name: w.Name, why: why, variant: variant})
			}
		}
		return s, ok
	}
}

// status is what the badge of a website says that is not active, as the list of websites has it.
func status(cx *core.Scope, w Website) (string, ui.BadgeVariant) {
	switch {
	case w.Status == zones.StatusMoved:
		return locales.Moved(cx), ui.BadgeDanger
	case w.Paused:
		return locales.Paused(cx), ui.BadgeWarn
	case w.Status == zones.StatusPending, w.Status == zones.StatusInitializing:
		return locales.Pending(cx), ui.BadgeAccent
	}
	return w.Status, ui.BadgeNeutral
}

// day is n in a line, with errors in the words for them.
func day(cx *core.Scope, n Numbers, errors func(*core.Scope, int) string) string {
	if n.Requests == 0 {
		return locales.Quiet(cx)
	}
	line := locales.Day(cx, int(n.Requests))
	if n.Errors > 0 {
		line += " · " + errors(cx, int(n.Errors))
	}
	return line
}

// failing are the parts of l with the most errors.
func failing(cx *core.Scope, l Load, errors func(*core.Scope, int) string) []item {
	var items []item
	for _, p := range l.Failing[:min(len(l.Failing), most)] {
		one := item{id: p.ID, name: p.Name, detail: locales.OfRequests(cx, int(p.Requests)), why: errors(cx, int(p.Errors)), variant: ui.BadgeNeutral}
		// The odd error is nothing to look into; a twentieth of the requests is.
		if p.Errors*20 >= p.Requests {
			one.variant = ui.BadgeDanger
		}
		items = append(items, one)
	}
	return items
}

// section shows p: a row for the service, then one for each item that needs a look.
func (v View) section(cx *core.Scope, p part) core.Node {
	open := func(item string) func() {
		if v.Open == nil {
			return nil
		}
		return func() { v.Open(p.service, item) }
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		head := ui.FormRow{Icon: p.icon, Title: p.title, TestID: p.service, OnPress: open("")}
		rows := func(more ...core.Node) core.Node {
			return ui.FormSection{TestID: "part-" + p.service, Children: append([]core.Node{kit.Row(head)}, more...)}
		}
		if err := p.err(); err != nil {
			return rows(trouble(cx, err, p.load))
		}
		s, ok := p.get()
		if !ok {
			head.Detail = locales.Loading(cx)
			return rows()
		}
		head.Detail = s.line
		var more []core.Node
		if s.note != nil {
			more = append(more, trouble(cx, s.note, p.again))
		}
		for i, one := range s.items {
			if i == most && len(s.items) > most+1 {
				more = append(more, kit.Row(ui.FormRow{Title: locales.More(cx, strconv.Itoa(len(s.items)-most)), TestID: p.service + "-more", OnPress: open("")}))
				break
			}
			more = append(more, kit.Row(ui.FormRow{Title: one.name, Detail: one.detail, TestID: p.service + "-" + one.id, OnPress: open(one.id), Control: core.View{Children: []core.Node{ui.Badge{Text: one.why, Variant: one.variant}}}}, func() string { return one.why }))
		}
		return rows(more...)
	})
}

// trouble says in one line why something is missing. Trying again helps against all but a refusal.
func trouble(cx *core.Scope, err error, retry func()) core.Node {
	text := kit.Explain(cx, err)
	row := ui.FormRow{Title: text, TestID: "trouble", Role: core.RoleStatus, Label: text, TitleStyle: core.Style{Color: core.ColorTextMuted, FontSize: 12}}
	if kind := session.KindOf(err); kind != session.KindForbidden && kind != session.KindSignedOut {
		row.Control = ui.Button{Text: locales.Retry(cx), Variant: ui.ButtonSecondary, TestID: "retry", OnPress: retry}
	}
	return row
}
