package firewall

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// day is the shortest period the events cover.
const day = 24 * time.Hour

// window is what the events tab asks for: the last span, and what query chooses of it.
type window struct {
	span  time.Duration
	query EventQuery
}

// now is w's query as of this moment.
func (w window) now() EventQuery {
	q := w.query
	q.Until = time.Now()
	q.Since = q.Until.Add(-w.span)
	return q
}

// batch is the first events of a window, with the query that found them, which older ones go on from.
type batch struct {
	query  EventQuery
	events []Event
}

// eventsTab is the security events, the newest first, and how many each action had.
type eventsTab struct {
	p      *page
	span   *core.Signal[string]
	action *core.Signal[string]
	// narrow leaves only the events with what it has, its times and action aside.
	narrow *core.Signal[EventQuery]
	// by is what the events are counted by, empty while they are listed.
	by     *core.Signal[EventPart]
	filter *eventFilter
	first  *core.Resource[batch]
	counts *core.Resource[[]ActionCount]
	// older are the events that followed first's; ended is whether there are no more.
	older *core.Signal[batch]
	ended *core.Signal[bool]
	more  *kit.Task
	// wanted is whether the events after the last one were asked for and have not come. The list asks once per number of rows, so what first brings again has to ask for them itself.
	wanted bool
	// crowded is whether a second had more events than Cloudflare gives at once, some of which are therefore not among older.
	crowded *core.Signal[bool]
	// loaded is the events the counts stand for where Cloudflare does not count, 0 where it does.
	loaded *core.Signal[int]
	tally  *core.Signal[[]ActionCount]

	open  *core.Signal[bool]
	shown *core.Signal[Event]
	// export saves what the period and the filter choose, also those events the list has not come to.
	export *kit.Export[Event]
	// refreshes counts how often the user asked for the counts by part again.
	refreshes *core.Signal[int]
}

func newEventsTab(p *page) *eventsTab {
	cx := p.cx
	e := &eventsTab{p: p, span: core.NewSignal(cx, day.String()), action: core.NewSignal(cx, ""), narrow: core.NewSignal(cx, EventQuery{}), by: core.NewSignal(cx, EventPart("")), refreshes: core.NewSignal(cx, 0), older: core.NewSignalFunc(cx, batch{}, nil), ended: core.NewSignal(cx, false), crowded: core.NewSignal(cx, false), more: kit.NewTask(cx),
		loaded: core.NewSignal(cx, 0), tally: core.NewSignalFunc[[]ActionCount](cx, nil, nil), open: core.NewSignal(cx, false), shown: core.NewSignal(cx, Event{})}
	e.filter, e.export = newEventFilter(e), kit.NewExport[Event](cx)
	seen := p.when(tabEvents)
	e.first = core.NewResource(cx, func() (window, bool) { _, ok := seen(); return e.window(), ok }, func(ctx context.Context, w window, _ core.ResourceInfo) (batch, error) {
		q := w.now()
		list, err := p.client.Events(ctx, p.ZoneID, q)
		return batch{query: q, events: list}, err
	})
	e.counts = core.NewResource(cx, func() (window, bool) {
		_, ok := seen()
		w := e.window()
		w.query.Action = ""
		return w, ok
	}, func(ctx context.Context, w window, _ core.ResourceInfo) ([]ActionCount, error) {
		return p.client.EventCounts(ctx, p.ZoneID, w.now())
	})
	cx.Effect(func() {
		b, _ := e.first.Get()
		e.more.Stop()
		e.more.Reset()
		if e.wanted {
			e.wanted = false
			cx.Post(e.loadMore)
		}
		e.older.Set(batch{query: b.query})
		e.ended.Set(len(b.events) < EventLimit)
		e.crowded.Set(false)
	})
	// Plans without counts, and only those, get the loaded events counted, before a choice of one action narrows them.
	cx.Effect(func() {
		if list, ok := e.counts.Get(); ok && e.counts.Err() == nil {
			e.tally.Set(list)
			e.loaded.Set(0)
			return
		}
		if b, ok := e.first.Get(); ok && e.counts.Err() != nil && b.query.Action == "" {
			all := e.all()
			e.tally.Set(Tally(all))
			e.loaded.Set(len(all))
		}
	})
	return e
}

// window is what the tab's controls choose.
func (e *eventsTab) window() window {
	span, _ := time.ParseDuration(e.span.Get())
	q := e.narrow.Get()
	q.Action = e.action.Get()
	return window{span, q}
}

// all are the events loaded so far.
func (e *eventsTab) all() []Event {
	b, _ := e.first.Get()
	older := e.older.Get()
	if older.query != b.query {
		return b.events
	}
	return append(slices.Clone(b.events), older.events...)
}

func (e *eventsTab) refresh() {
	e.first.Refetch()
	e.counts.Refetch()
	e.refreshes.Update(func(n int) int { return n + 1 })
}

// choose leaves only the events q has the parts of, of every action: the counts by action are of those then.
func (e *eventsTab) choose(q EventQuery) {
	e.action.Set("")
	e.narrow.Set(q)
}

// exportItem leaves out the query of an address, where sites have tokens and the like.
func (e *eventsTab) exportItem(cx *core.Scope) core.Node {
	none := func() bool {
		b, _ := e.first.Get()
		return e.first.State() != core.ResourceReady || len(b.events) == 0
	}
	return e.export.Item(cx, none, func() string { return "firewall-events-" + cmp.Or(e.p.ZoneName, e.p.ZoneID) }, []string{"time", "action", "source", "rule", "rule_id", "ip", "country", "asn", "method", "host", "path", "user_agent", "ray_id"},
		func() func(ctx context.Context, heard func(n int)) ([]Event, error) {
			b, _ := e.first.Get()
			return func(ctx context.Context, heard func(n int)) ([]Event, error) {
				all, crowded, err := e.p.client.AllEvents(ctx, e.p.ZoneID, b.query, heard)
				if crowded {
					e.p.cx.Post(func() {
						if e.older.GetUntracked().query == b.query {
							e.crowded.Set(true)
						}
					})
				}
				return all, err
			}
		}, func(ev Event) []string {
			return []string{sheet.Time(ev.Time), ev.Action, ev.Source, ev.Description, ev.RuleID, ev.IP, ev.Country, ev.ASN, ev.Method, ev.Host, ev.Path, ev.UserAgent, ev.Ray}
		})
}

// loadMore adds the events before the last one.
func (e *eventsTab) loadMore() {
	b := core.Untracked(e.p.cx, func() batch { b, _ := e.first.Get(); return b })
	if e.ended.GetUntracked() || len(b.events) == 0 {
		return
	}
	e.wanted = true
	if core.Untracked(e.p.cx, func() bool { return e.first.Loading() || e.more.Busy() }) {
		return
	}
	older := e.older.GetUntracked()
	all := append(slices.Clone(b.events), older.events...)
	seen := map[string]bool{}
	for _, old := range all {
		seen[old.Key()] = true
	}
	known := func(n Event) bool { return seen[n.Key()] }
	q := b.query
	q.Until = all[len(all)-1].Time
	var next []Event
	crowded := false
	e.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = e.p.client.Events(ctx, e.p.ZoneID, q)
		if err != nil || len(next) < EventLimit || slices.ContainsFunc(next, func(n Event) bool { return !known(n) }) {
			return err
		}
		// A second full of events answers with the same newest ones each time, so the rest of it is out of reach, and what came before it is not.
		crowded = true
		q.Until = q.Until.Truncate(time.Second).Add(-time.Second)
		if q.Until.Before(q.Since) {
			next = nil
			return nil
		}
		next, err = e.p.client.Events(ctx, e.p.ZoneID, q)
		return err
	}, func() {
		// Another period, action or filter was chosen meanwhile.
		if e.older.GetUntracked().query != b.query {
			return
		}
		e.wanted = false
		fresh := slices.DeleteFunc(slices.Clone(next), known)
		e.ended.Set(len(next) < EventLimit)
		if crowded {
			e.crowded.Set(true)
		}
		e.older.Set(batch{query: b.query, events: append(slices.Clone(older.events), fresh...)})
	})
}

// featureText is what the feature behind an event is called.
func featureText(cx *core.Scope, source string) string {
	switch name := strings.ToLower(source); name {
	case "firewallcustom", "firewallrules":
		return locales.SourceCustom(cx)
	case "firewallmanaged", "waf":
		return locales.SourceManaged(cx)
	case "ratelimit":
		return locales.SourceRateLimit(cx)
	case "ip", "iprange", "country", "asn":
		return locales.SourceAccess(cx)
	case "uablock":
		return locales.SourceUa(cx)
	case "bic":
		return locales.Bic(cx)
	case "hot":
		return locales.Hot(cx)
	case "zonelockdown":
		return locales.ZoneLockdown(cx)
	case "securitylevel":
		return locales.SecurityLevel(cx)
	case "l7ddos":
		return locales.SourceDdos(cx)
	case "botfight", "botmanagement":
		return locales.SourceBots(cx)
	}
	return source
}

func (e *eventsTab) view(cx *core.Scope) core.Node {
	spans := []ui.Option[string]{{Value: day.String(), Label: locales.LastDay(cx)}, {Value: (7 * day).String(), Label: locales.LastWeek(cx)}, {Value: (30 * day).String(), Label: locales.LastMonth(cx)}}
	bar := core.HStack(core.Style{Gap: 8, RowGap: 6, Wrap: core.Wrap, Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		ui.Select[string]{Options: spans, Value: e.span.Get, OnChange: func(s string) {
			e.action.Set("")
			e.span.Set(s)
		}, Label: locales.Span(cx), Style: core.Style{Width: core.Pt(150)}, TestID: "span"},
		ui.Button{Text: locales.Filter(cx), Icon: lucide.ListFilter, Variant: ui.ButtonSecondary, OnPress: e.filter.show, TestID: "filter"},
		e.filter.chips(cx),
		e.chips(cx),
		core.Show{When: e.crowded.Get, Then: func(cx *core.Scope) core.Node {
			return core.Text{Content: locales.Crowded(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "crowded"}
		}})
	name := func(ev Event) string { return strings.TrimSpace(ev.Method + " " + ev.Path) }
	table := kit.Async[batch]{Resource: e.first, IsEmpty: func(b batch) bool { return len(b.events) == 0 },
		Empty: kit.Blank{Icon: lucide.ShieldCheck, Title: locales.NoEvents(cx), TestID: "no-events"},
		Then: func(cx *core.Scope, _ func() batch) core.Node {
			return kit.Table[Event]{TestID: "event", Label: locales.Events(cx), Rows: e.all, Key: Event.Key, Name: name, OnLoadMore: e.loadMore,
				OnOpen: func(ev Event) {
					e.shown.Set(ev)
					e.open.Set(true)
				},
				Columns: []kit.Column[Event]{
					{Title: locales.Request(cx), Flex: 3, Text: name},
					{Title: locales.Action(cx), Width: 158, Trailing: true, Text: func(ev Event) string { return actionText(cx, ev.Action) }, Cell: func(cx *core.Scope, row func() Event) core.Node {
						return actionBadge(cx, func() string { return row().Action })
					}},
					{Title: locales.Rule(cx), Flex: 2, Wide: true, Text: func(ev Event) string {
						if ev.Description != "" {
							return ev.Description
						}
						return featureText(cx, ev.Source)
					}},
					{Title: locales.Ip(cx), Flex: 2, Mono: true, Text: func(ev Event) string { return ev.IP }},
					{Title: locales.Country(cx), Width: 52, Text: func(ev Event) string { return ev.Country }},
					{Title: locales.Time(cx), Width: 88, Text: func(ev Event) string { return kit.Ago(cx, ev.Time) }},
				}}
		}}
	failed := func() error {
		if e.first.Err() != nil {
			return nil
		}
		return e.more.Err()
	}
	list := core.Dynamic(func(cx *core.Scope) core.Node {
		if by := e.by.Get(); by != "" {
			return kit.Scroll(e.top(cx, by))
		}
		return core.VStack(ui.FillRest, table, kit.Trouble(cx, failed, e.loadMore))
	})
	return core.VStack(ui.FillRest, bar, e.parts(cx), list, e.info(cx), e.filter.form(cx), e.p.access.form(cx))
}

// chips are the counts by action, each of which leaves only its events.
func (e *eventsTab) chips(cx *core.Scope) core.Node {
	chip := func(cx *core.Scope, action string, text func() string) core.Node {
		on := core.NewMemo(cx, func() bool { return e.action.Get() == action })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			variant := ui.ButtonOutline
			if on.Get() {
				variant = ui.ButtonTinted
			}
			return ui.Button{TextFunc: text, Variant: variant, Size: ui.SizeSmall, OnPress: func() { e.action.Set(action) }, TestID: "count-" + action}
		})
	}
	total := func() string {
		n := 0
		for _, c := range e.tally.Get() {
			n += c.Count
		}
		return locales.AllEvents(cx) + " " + kit.Count(cx, float64(n))
	}
	return core.Show{When: func() bool { return len(e.tally.Get()) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.HStack(core.Style{Gap: 6, RowGap: 6, Wrap: core.Wrap, FlexShrink: core.Shrink(1)},
			chip(cx, "", total),
			core.Each(e.tally.Get, func(c ActionCount) string { return c.Action }, func(cx *core.Scope, item func() ActionCount, _ func() int) core.Node {
				action := core.Untracked(cx, item).Action
				return chip(cx, action, func() string { return actionText(cx, action) + " " + kit.Count(cx, float64(item().Count)) })
			}),
			core.Show{When: func() bool { return e.loaded.Get() > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return locales.CountedLoaded(cx, e.loaded.Get()) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "counted-loaded"}
			}})
	}}
}

// info shows the whole of an event.
func (e *eventsTab) info(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		ev := e.shown.Get()
		var rows []core.Node
		add := func(title, value string) {
			if value != "" {
				rows = append(rows, kit.Value(cx, title, func() string { return value }))
			}
		}
		network := ev.ASN
		if network != "" {
			network = "AS" + strings.TrimPrefix(network, "AS")
		}
		rows = append(rows, ui.FormRow{Title: locales.Action(cx), Value: func() string { return actionText(cx, ev.Action) }}, ui.FormRow{Title: locales.Feature(cx), Value: func() string { return featureText(cx, ev.Source) }})
		if ev.Description != "" {
			rows = append(rows, ui.FormRow{Title: locales.Rule(cx), Detail: ev.Description})
		}
		rows = append(rows, ui.FormRow{Title: locales.Time(cx), Value: func() string { return kit.Time(cx, ev.Time) }})
		if ev.Country != "" {
			rows = append(rows, ui.FormRow{Title: locales.Country(cx), Value: func() string { return ev.Country }})
		}
		add(locales.Ip(cx), ev.IP)
		add(locales.Network(cx), network)
		add(locales.Ray(cx), ev.Ray)
		children := []core.Node{ui.FormSection{Children: rows}}
		if request := strings.TrimSpace(ev.Method + " " + ev.Host + ev.Path + ev.Query); request != "" {
			children = append(children, kit.Field{Label: locales.Request(cx), Control: code(request, "event-request")})
		}
		if ev.UserAgent != "" {
			children = append(children, kit.Field{Label: locales.UserAgent(cx), Control: code(ev.UserAgent, "event-agent")})
		}
		return kit.Info{Open: e.open, Title: locales.Event(cx), Children: append(children, e.actions(cx, ev)), TestID: "event-info"}
	})
}

// actions go on from an event: to the ones like it, and to a rule about its address.
func (e *eventsTab) actions(cx *core.Scope, ev Event) core.Node {
	open := core.NewSignal(cx, false)
	var alike []core.Node
	for _, by := range EventParts {
		if value := ev.Part(by); value != "" {
			alike = append(alike, ui.MenuItem{Text: e.partText(cx, by, value), TestID: "only-" + string(by), OnSelect: func() {
				e.open.Set(false)
				e.by.Set("")
				e.choose(e.narrow.GetUntracked().With(by, value))
			}})
		}
	}
	row := []core.Node{ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, Label: locales.ShowOnly(cx), TestID: "show-only", MaxHeight: 320,
		Trigger: ui.Button{Text: locales.ShowOnly(cx), Icon: lucide.ListFilter, Variant: ui.ButtonSecondary}, Placement: core.PlaceTop, Align: core.AlignStart, Children: alike}}
	if ev.IP != "" {
		row = append(row, ui.Button{Text: locales.AddAccess(cx), Icon: lucide.ShieldBan, Variant: ui.ButtonSecondary, TestID: "event-access", OnPress: func() {
			e.open.Set(false)
			e.p.access.edit(AccessRule{Value: ev.IP, Mode: Block})
		}})
	}
	return core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap}, row...)
}
