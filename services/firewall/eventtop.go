package firewall

import (
	"context"
	"net/netip"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// partTitle is what by is called.
func partTitle(cx *core.Scope, by EventPart) string {
	switch by {
	case ByIP:
		return locales.Ip(cx)
	case ByCountry:
		return locales.Country(cx)
	case ByPath:
		return locales.Path(cx)
	case ByHost:
		return locales.Host(cx)
	}
	return locales.Rule(cx)
}

// ruleName is what the rule id is called: as in the lists of rules, or in the events it caused. Cloudflare's own rules are only in the latter.
func (e *eventsTab) ruleName(id string) string {
	for _, list := range []*ruleList{e.p.custom, e.p.limits} {
		set, _ := list.rules.Get()
		if i := slices.IndexFunc(set.Rules, func(r Rule) bool { return r.ID == id && r.Description != "" }); i >= 0 {
			return set.Rules[i].Description
		}
	}
	all := e.all()
	if i := slices.IndexFunc(all, func(ev Event) bool { return ev.RuleID == id && ev.Description != "" }); i >= 0 {
		return all[i].Description
	}
	return id
}

// partText names a value of by together with what it is.
func (e *eventsTab) partText(cx *core.Scope, by EventPart, value string) string {
	if by == ByRule {
		value = e.ruleName(value)
	}
	return partTitle(cx, by) + " " + value
}

// parts choose between the list of the events and their counts by a part.
func (e *eventsTab) parts(cx *core.Scope) core.Node {
	labels := map[EventPart]*core.Ref{}
	option := func(by EventPart, label, id string) ui.Option[EventPart] {
		labels[by] = &core.Ref{}
		return ui.Option[EventPart]{Value: by, Label: label, TestID: id, Content: core.Text{Content: label, MaxLines: 1, Ref: labels[by]}}
	}
	tabs := ui.Tabs[EventPart]{Size: ui.SizeSmall, Label: locales.EventsBy(cx), TestID: "events-by", Value: e.by.Get, OnChange: e.by.Set, Options: []ui.Option[EventPart]{
		option("", locales.Newest(cx), "by-none"), option(ByIP, locales.TopIps(cx), "by-ip"), option(ByCountry, locales.TopCountries(cx), "by-country"),
		option(ByPath, locales.TopPaths(cx), "by-path"), option(ByHost, locales.TopHosts(cx), "by-host"), option(ByRule, locales.TopRules(cx), "by-rule")}}
	cx.Effect(func() {
		labels[e.by.Get()].Reveal(core.RevealOptions{Horizontal: core.ScrollAlignCenter, Animated: true})
	})
	// They scroll sideways where they do not fit, as on a phone.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}}, Children: []core.Node{core.Scroll{Horizontal: true, HideIndicator: true, Children: []core.Node{tabs}}}}
}

// topSource is what a load of the counts by a part depends on.
type topSource struct {
	window    window
	refreshes int
}

// counted is the counts by a part, or none where Cloudflare does not count.
type counted struct {
	shares []EventShare
	none   bool
}

// top is what most of the chosen events have for by. Pressing one leaves only its events.
func (e *eventsTab) top(cx *core.Scope, by EventPart) core.Node {
	counts := core.NewResource(cx, func() (topSource, bool) { return topSource{e.window(), e.refreshes.Get()}, true }, func(ctx context.Context, s topSource, _ core.ResourceInfo) (counted, error) {
		shares, err := e.p.client.TopEvents(ctx, e.p.ZoneID, s.window.now(), by)
		if uncounted(err) {
			return counted{none: true}, nil
		}
		return counted{shares: shares}, err
	})
	return kit.Async[counted]{Resource: counts, Then: func(cx *core.Scope, get func() counted) core.Node {
		none := core.NewMemo(cx, func() bool { return get().none })
		return core.Dynamic(func(cx *core.Scope) core.Node {
			if !none.Get() {
				return e.shares(cx, by, func() []EventShare { return get().shares })
			}
			// The events counted instead can be loading or have failed too, which is not the same as none.
			return kit.Async[batch]{Resource: e.first, Then: func(cx *core.Scope, _ func() batch) core.Node {
				return core.VStack(core.Style{Gap: 8},
					core.Show{When: func() bool { return len(e.all()) > 0 }, Then: func(cx *core.Scope) core.Node {
						return core.Text{ContentFunc: func() string { return locales.CountedLoaded(cx, len(e.all())) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "top-loaded"}
					}},
					e.shares(cx, by, func() []EventShare { return TopOf(e.all(), by) }))
			}}
		})
	}}
}

// shares lists the counts by a part.
func (e *eventsTab) shares(cx *core.Scope, by EventPart, shares func() []EventShare) core.Node {
	row := func(cx *core.Scope, item func() EventShare, _ func() int) core.Node {
		value := core.Untracked(cx, item).Value
		name := func() string {
			if by == ByRule {
				return e.ruleName(value)
			}
			return value
		}
		count := func() string { return kit.Count(cx, float64(item().Count)) }
		part := func() float64 {
			list := shares()
			if len(list) == 0 {
				return 0
			}
			return float64(item().Count) / float64(max(list[0].Count, 1))
		}
		return kit.Row(ui.FormRow{TitleFunc: name, TitleMaxLines: 2, TestID: "top-" + value,
			Below:   core.View{Style: core.Style{Margin: core.Edges{Top: 5, Bottom: 2}}, Children: []core.Node{ui.Meter{Value: part}}},
			Control: kit.Aside(count),
			OnPress: func() {
				e.by.Set("")
				e.choose(e.narrow.GetUntracked().With(by, value))
			}}, count)
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if len(shares()) == 0 {
			return kit.Blank{Icon: lucide.ShieldCheck, Title: locales.NoEvents(cx), TestID: "no-top"}
		}
		return ui.FormSection{TestID: "top", Children: []core.Node{core.Each(shares, func(s EventShare) string { return s.Value }, row)}}
	})
}

// eventFilter is the dialog that chooses events by their parts, and what it has chosen.
type eventFilter struct {
	e     *eventsTab
	open  *core.Signal[bool]
	typed map[EventPart]*core.Signal[string]
}

func newEventFilter(e *eventsTab) *eventFilter {
	f := &eventFilter{e: e, open: core.NewSignal(e.p.cx, false), typed: map[EventPart]*core.Signal[string]{}}
	for _, by := range EventParts {
		f.typed[by] = core.NewSignal(e.p.cx, "")
	}
	return f
}

func (f *eventFilter) show() {
	for by, text := range f.typed {
		text.Set(f.e.narrow.GetUntracked().Part(by))
	}
	f.open.Set(true)
}

// clean is value as Cloudflare writes it in an event, and whether it can stand in one.
func (by EventPart) clean(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true
	}
	switch by {
	case ByIP:
		address, err := netip.ParseAddr(value)
		return address.String(), err == nil
	case ByCountry:
		value = strings.ToUpper(value)
		// Tor is a country of its own, T1.
		return value, len(value) == 2 && !strings.ContainsFunc(value, func(r rune) bool { return (r < 'A' || r > 'Z') && (r < '0' || r > '9') })
	case ByPath:
		return value, strings.HasPrefix(value, "/") && !strings.Contains(value, "?")
	case ByHost:
		return strings.ToLower(value), !strings.ContainsAny(value, "/ ")
	}
	return value, true
}

func (f *eventFilter) form(cx *core.Scope) core.Node {
	wrong := func(by EventPart) func() bool {
		return func() bool { _, ok := by.clean(f.typed[by].Get()); return !ok }
	}
	field := func(by EventPart, id, example, rule string) core.Node {
		t := kit.TextField(partTitle(cx, by), f.typed[by], ui.Input{Placeholder: example, AutoFocus: by == ByIP, Invalid: wrong(by), TestID: id})
		t.Rule = rule
		return t
	}
	rules := func() []ui.Option[string] {
		options := []ui.Option[string]{{Value: "", Label: locales.AnyRule(cx)}}
		add := func(id, name string) {
			if id != "" && !slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == id }) {
				options = append(options, ui.Option[string]{Value: id, Label: name})
			}
		}
		add(f.typed[ByRule].Get(), f.e.ruleName(f.typed[ByRule].Get()))
		for _, ev := range f.e.all() {
			add(ev.RuleID, f.e.ruleName(ev.RuleID))
		}
		return options
	}
	return kit.Form{Open: f.open, Title: locales.FilterEvents(cx), Action: locales.Filter(cx), TestID: "filter-form", Reads: true,
		Valid: func() bool {
			return !slices.ContainsFunc(EventParts, func(by EventPart) bool { return wrong(by)() })
		},
		Fields: []core.Node{
			field(ByIP, "filter-ip", "203.0.113.7", locales.BadAddress(cx)),
			field(ByCountry, "filter-country", "NL", locales.BadCountry(cx)),
			field(ByPath, "filter-path", "/login", locales.BadPath(cx)),
			field(ByHost, "filter-host", "www.example.com", locales.BadHost(cx)),
			kit.Field{Label: locales.Rule(cx), Control: ui.Select[string]{OptionsFunc: rules, Value: f.typed[ByRule].Get, OnChange: f.typed[ByRule].Set, Label: locales.Rule(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "filter-rule"}},
		},
		Submit: func() func(context.Context) error {
			var q EventQuery
			for _, by := range EventParts {
				value, _ := by.clean(f.typed[by].GetUntracked())
				q = q.With(by, value)
			}
			f.e.choose(q)
			return func(context.Context) error { return nil }
		}}
}

// chips are the parts chosen, each of which a press takes away, and a rule about the address among them.
func (f *eventFilter) chips(cx *core.Scope) core.Node {
	chosen := func() []EventPart {
		return slices.DeleteFunc(slices.Clone(EventParts), func(by EventPart) bool { return f.e.narrow.Get().Part(by) == "" })
	}
	return core.Group{core.Each(chosen, func(by EventPart) string { return string(by) }, func(cx *core.Scope, item func() EventPart, _ func() int) core.Node {
		by := core.Untracked(cx, item)
		text := func() string { return f.e.partText(cx, by, f.e.narrow.Get().Part(by)) }
		return ui.Button{TextFunc: text, LabelFunc: func() string { return locales.RemoveFilter(cx, text()) }, Icon: lucide.X, Variant: ui.ButtonTinted, Size: ui.SizeSmall, TestID: "filtered-" + string(by), Style: core.Style{MaxWidth: core.Pct(100)},
			OnPress: func() { f.e.choose(f.e.narrow.GetUntracked().With(by, "")) }}
	}), core.Show{When: func() bool { return f.e.narrow.Get().IP != "" }, Then: func(cx *core.Scope) core.Node {
		return ui.Button{Text: locales.AddAccess(cx), Icon: lucide.ShieldBan, Variant: ui.ButtonOutline, Size: ui.SizeSmall, TestID: "filtered-access", OnPress: func() { f.e.p.access.edit(AccessRule{Value: f.e.narrow.GetUntracked().IP, Mode: Block}) }}
	}}}
}
