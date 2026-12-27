package loadbalancing

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/loadbalancing/locales"
)

// detail is the page of one item of a list, which shows what the list last had of it.
func detail[T any](p *page, cx *core.Scope, list *core.Resource[[]T], item func() (T, bool), id, title string, name func(T) string, edit, remove func(T), sections func(cx *core.Scope, get func() T) core.Node) base.NavPage {
	get := func() T { v, _ := item(); return v }
	there := func() bool { _, ok := item(); return ok }
	now := func() T { return core.Untracked(cx, get) }
	return kit.Page{TitleFunc: func() string { return name(get()) }, TestID: id, Back: func() { p.nav.Pop(1) },
		Body: kit.Async[[]T]{Resource: list, IsEmpty: func([]T) bool { return !there() }, Empty: kit.Blank{Icon: lucide.SearchX, Title: title, TestID: "gone"}, Then: func(cx *core.Scope, _ func() []T) core.Node { return sections(cx, get) }},
		Actions: []core.Node{kit.Refresh(cx, p.loading, p.refresh),
			kit.More(core.NewSignal(cx, false), locales.More(cx), kit.InDashboard(cx, p.dash()),
				ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", Disabled: func() bool { return !there() }, OnSelect: func() { remove(now()) }}),
			ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, TestID: "edit", Disabled: func() bool { return !there() }, OnPress: func() { edit(now()) }}}}.Screen(cx)
}

func (p *page) balancerPage(cx *core.Scope, id string) base.NavPage {
	return detail(p, cx, p.balancers, func() (Balancer, bool) { return p.balancerOf(id) }, "balancer-page", locales.Gone(cx), func(b Balancer) string { return b.Name }, p.balancer.ask, func(b Balancer) {
		p.confirm.AskTyped(b.Name, locales.DeleteTitle(p.cx, b.Name), locales.DeleteBalancerText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteBalancer(ctx, p.ZoneID, id) }, func() {
			kit.Notify(p.cx, locales.Deleted(p.cx))
			p.balancers.Refetch()
			p.nav.Remove(func(at place) bool { return at.balancer == id })
		})
	}, p.balancerSections)
}

func (p *page) balancerSections(cx *core.Scope, get func() Balancer) core.Node {
	pools := func() []string { return get().Pools }
	row := func(cx *core.Scope, item func() string, index func() int) core.Node {
		state := func() (string, ui.BadgeVariant) {
			o, ok := p.poolOf(item())
			if !ok {
				return locales.Unknown(cx), ui.BadgeNeutral
			}
			return p.poolState(cx, o)
		}
		said := func() string { text, _ := state(); return text }
		return kit.Row(ui.FormRow{TitleFunc: func() string {
			// Only in order does the number mean something.
			if get().Steering != SteerOff {
				return p.poolName(item())
			}
			return strconv.Itoa(index()+1) + " · " + p.poolName(item())
		}, Control: badge("pool-state", state), TestID: "balancer-pool", OnPress: func() { p.nav.Push(place{pool: core.Untracked(cx, item)}) }}, said)
	}
	text := func(title string, value func(Balancer) string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return value(get()) }}
	}
	return kit.Scroll(
		ui.FormSection{FooterFunc: func() string {
			if !get().Enabled {
				return locales.OffBalancer(cx)
			}
			return ""
		}, Children: []core.Node{
			ui.FormRow{Title: locales.On(cx), Control: ui.Switch{Label: locales.On(cx), Checked: func() bool { return get().Enabled }, Disabled: p.switching.Busy, TestID: "balancer-on", OnChange: func(on bool) { p.turnBalancer(core.Untracked(cx, get), on) }}},
			ui.FormRow{Title: locales.Health(cx), Control: badge("balancer-state", func() (string, ui.BadgeVariant) { return p.balancerState(cx, get()) })},
		}},
		ui.FormSection{Title: locales.Pools(cx), TestID: "balancer-pools", FooterFunc: func() string {
			if get().Mapped {
				return locales.Mapped(cx)
			}
			return ""
		}, Children: []core.Node{core.Each(pools, func(id string) string { return id }, row),
			ui.FormRow{Title: locales.Fallback(cx), Value: func() string { return p.poolName(get().Fallback) }}}},
		ui.FormSection{Title: locales.Settings(cx), Children: []core.Node{
			kit.Value(cx, locales.Hostname(cx), func() string { return get().Name }),
			core.Show{When: func() bool { return get().Description != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Note(cx), DetailFunc: func() string { return get().Description }}
			}},
			text(locales.Steering(cx), func(b Balancer) string { return steerText(cx, b.Steering) }),
			text(locales.Affinity(cx), func(b Balancer) string { return affinityText(cx, b.Affinity) }),
			text(locales.Proxied(cx), func(b Balancer) string { return kit.OnOff(cx, b.Proxied) }),
		}},
	)
}

func steerText(cx *core.Scope, steering string) string {
	switch steering {
	case SteerOff:
		return locales.SteerOrder(cx)
	case SteerRandom:
		return locales.SteerRandom(cx)
	case SteerFastest:
		return locales.SteerFastest(cx)
	case SteerNearest:
		return locales.SteerNearest(cx)
	case SteerRequests:
		return locales.SteerRequests(cx)
	case SteerConnections:
		return locales.SteerConnections(cx)
	case SteerRegion:
		return locales.SteerRegion(cx)
	case SteerHash:
		return locales.SteerHash(cx)
	}
	return steering
}

func affinityText(cx *core.Scope, affinity string) string {
	switch affinity {
	case AffinityNone:
		return locales.AffinityNone(cx)
	case AffinityCookie:
		return locales.AffinityCookie(cx)
	case AffinityAddress:
		return locales.AffinityAddress(cx)
	case AffinityHeader:
		return locales.AffinityHeader(cx)
	}
	return affinity
}

func (p *page) poolPage(cx *core.Scope, id string) base.NavPage {
	return detail(p, cx, p.pools, func() (Pool, bool) { return p.poolOf(id) }, "pool-page", locales.Gone(cx), func(o Pool) string { return o.Name }, p.pool.ask, func(o Pool) {
		p.confirm.AskTyped(o.Name, locales.DeleteTitle(p.cx, o.Name), locales.DeletePoolText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeletePool(ctx, p.AccountID, id) }, func() {
			kit.Notify(p.cx, locales.Deleted(p.cx))
			p.pools.Refetch()
			p.nav.Remove(func(at place) bool { return at.pool == id })
		})
	}, p.poolSections)
}

func (p *page) poolSections(cx *core.Scope, get func() Pool) core.Node {
	now := func() Pool { return core.Untracked(cx, get) }
	server := func(cx *core.Scope, item func() Origin, _ func() int) core.Node {
		found := func() OriginHealth { return p.healthOf(get().ID).Origins[item().Address] }
		return ui.FormRow{TitleFunc: func() string { return item().name() }, TestID: "server",
			DetailFunc: func() string {
				parts := []string{item().target()}
				if took := found().Took; took > 0 {
					parts = append(parts, strconv.FormatInt(took.Round(time.Millisecond).Milliseconds(), 10)+" ms")
				}
				return strings.Join(parts, " · ")
			},
			Below: core.Show{When: func() bool { return found().Failure != "" && item().Enabled }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return found().Failure }, Selectable: core.SelectableOn, TestID: "server-failure", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger})}
			}},
			Control: core.HStack(core.Style{Gap: 6, FlexShrink: core.NoShrink},
				badge("server-state", func() (string, ui.BadgeVariant) {
					if !item().Enabled {
						return locales.Off(cx), ui.BadgeNeutral
					}
					h := found().Health
					return healthText(cx, h), healthBadge(h)
				}),
				ui.Switch{LabelFunc: func() string { return item().name() }, Checked: func() bool { return item().Enabled }, Disabled: p.switching.Busy, Size: ui.SizeSmall, TestID: "server-on", OnChange: func(on bool) { p.turnOrigin(now(), core.Untracked(cx, item), on) }},
				ui.IconButton{Icon: lucide.Pencil, LabelFunc: func() string { return locales.EditNamed(cx, item().name()) }, TestID: "server-edit", OnPress: func() { p.origin.ask(now(), core.Untracked(cx, item)) }},
			)}
	}
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.On(cx), Control: ui.Switch{Label: locales.On(cx), Checked: func() bool { return get().Enabled }, Disabled: p.switching.Busy, TestID: "pool-page-on", OnChange: func(on bool) { p.turnPool(now(), on) }}},
			ui.FormRow{Title: locales.Health(cx), Control: badge("pool-page-state", func() (string, ui.BadgeVariant) { return p.poolState(cx, get()) })},
		}},
		ui.FormSection{Title: locales.Servers(cx), TestID: "servers", Children: []core.Node{
			core.Each(func() []Origin { return get().Origins }, func(o Origin) string { return o.Address }, server),
			ui.FormRow{Title: locales.AddServer(cx), Variant: ui.FormRowAccent, TestID: "add-server", OnPress: func() { p.origin.ask(now(), Origin{Enabled: true, Weight: 1}) }},
		}},
		ui.FormSection{Title: locales.Settings(cx), Children: []core.Node{
			core.Show{When: func() bool { return get().Description != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.Note(cx), DetailFunc: func() string { return get().Description }}
			}},
			ui.FormRow{Title: locales.Monitor(cx), Value: func() string { return p.monitoredBy(cx, get()) }},
			ui.FormRow{Title: locales.Least(cx), Value: func() string { return kit.Count(cx, float64(get().Least)) }},
			ui.FormRow{Title: locales.Steering(cx), Value: func() string { return steerText(cx, get().Steering) }},
			ui.FormRow{Title: locales.Regions(cx), DetailFunc: func() string {
				var names []string
				for _, r := range get().Regions {
					names = append(names, regionText(cx, r))
				}
				if len(names) == 0 {
					return locales.RegionAll(cx)
				}
				return strings.Join(names, locales.Comma(cx))
			}},
		}},
	)
}

func (p *page) monitoredBy(cx *core.Scope, o Pool) string {
	switch {
	case o.Group != "":
		return locales.MonitorGroup(cx)
	case o.Monitor == "":
		return locales.NoMonitor(cx)
	}
	return p.monitorName(o.Monitor)
}

func regionText(cx *core.Scope, region string) string {
	switch region {
	case "WNAM":
		return locales.RegionWnam(cx)
	case "ENAM":
		return locales.RegionEnam(cx)
	case "NSAM":
		return locales.RegionNsam(cx)
	case "SSAM":
		return locales.RegionSsam(cx)
	case "WEU":
		return locales.RegionWeu(cx)
	case "EEU":
		return locales.RegionEeu(cx)
	case "NAF":
		return locales.RegionNaf(cx)
	case "SAF":
		return locales.RegionSaf(cx)
	case "ME":
		return locales.RegionMe(cx)
	case "SAS":
		return locales.RegionSas(cx)
	case "SEAS":
		return locales.RegionSeas(cx)
	case "NEAS":
		return locales.RegionNeas(cx)
	case "OC":
		return locales.RegionOc(cx)
	case AllRegions:
		return locales.RegionAll(cx)
	}
	return region
}
