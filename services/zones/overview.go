package zones

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// overview is a zone's first page.
type overview struct {
	*site
	cx      *core.Scope
	id      string
	zone    *core.Resource[Zone]
	quick   *settings
	confirm *kit.Confirm
	task    *kit.Task
	// level is the security level to go back to when Under Attack mode ends.
	level string
}

// overview is the first page of the zone first, which holds only its ID when nothing more is known yet.
func (s *site) overview(cx *core.Scope, first Zone, back func()) kit.Page {
	o := &overview{site: s, cx: cx, id: first.ID, confirm: kit.NewConfirm(cx), task: kit.NewTask(cx), level: DefaultSecurityLevel,
		quick: newSettings(cx, s.client, first.ID, DevelopmentMode, SecurityLevel)}
	load := func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Zone, error) {
		return s.client.Get(ctx, first.ID)
	}
	if first.Name == "" {
		o.zone = core.NewResource(cx, nil, load)
	} else {
		o.zone = core.NewResourceWithValue(cx, first, nil, load)
	}
	t := newTraffic(cx, s.client, first.ID, func() bool { z, _ := o.zone.Get(); return z.Status == StatusActive })
	refresh := kit.Refresh(cx, func() bool { return o.zone.Loading() || o.quick.busy() }, func() {
		o.zone.Refetch()
		o.quick.resource.Refetch()
		t.refresh()
	})
	return kit.Page{TitleFunc: func() string { z, _ := o.zone.Get(); return z.Name }, TestID: "zone-page", Back: back, Actions: []core.Node{refresh, o.menu(cx)},
		Body: core.Group{o.confirm, kit.Async[Zone]{Resource: o.zone, Then: func(cx *core.Scope, get func() Zone) core.Node {
			waiting := func() bool {
				z := get()
				return z.Status != StatusActive && (z.partial() && z.VerificationKey != "" || !z.partial() && len(z.NameServers) > 0)
			}
			return kit.Scroll(
				core.HStack(core.Style{Gap: 8}, zoneBadge(cx, get),
					core.Text{ContentFunc: func() string { return plan(get()) }, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}),
				core.Show{When: waiting, Then: func(cx *core.Scope) core.Node {
					return core.Show{When: func() bool { return get().partial() }, Then: func(cx *core.Scope) core.Node { return o.verify(cx, get) }, Else: func(cx *core.Scope) core.Node { return o.setup(cx, get) }}
				}},
				o.tiles(cx, get),
				core.Show{When: func() bool { return get().Status == StatusActive }, Then: t.section},
				o.actions(cx, get),
				o.details(cx, get, waiting),
			)
		}}}}
}

// servers is a row for each name server, to copy.
func servers(cx *core.Scope, get func() Zone) core.Node {
	list := func() []string { return get().NameServers }
	return core.Each(list, func(s string) string { return s }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
		return ui.FormRow{Title: item(), Control: kit.CopyButton(cx, item(), item), TestID: "server-" + item()}
	})
}

// setup is what is left to do before Cloudflare answers for the zone: its records first, since the name servers take the domain away from those it has now.
func (o *overview) setup(cx *core.Scope, get func() Zone) core.Node {
	return core.Group{core.Show{When: func() bool {
		return !get().secondary() && slices.ContainsFunc(o.pages, func(p Page) bool { return p.ID == "dns" })
	}, Then: func(cx *core.Scope) core.Node {
		return ui.FormSection{TestID: "bring-records", Children: []core.Node{ui.FormRow{Title: locales.BringRecords(cx), Detail: locales.BringRecordsDetail(cx),
			Control: ui.Button{Text: locales.FindRecords(cx), Variant: ui.ButtonSecondary, TestID: "find-records", OnPress: func() { o.nav.Push(route{zone: core.Untracked(cx, get), page: scanPage}) }}}}}
	}}, ui.FormSection{Title: locales.SetServers(cx), TestID: "setup", Children: []core.Node{
		// The keys of the provider before Cloudflare stay with the registry, and in resolvers' caches for as long as the DS record's TTL after that, and Cloudflare's answers do not match them. A secondary zone keeps that provider.
		core.Show{When: func() bool { return !get().secondary() }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.DnssecFirst(cx), Detail: locales.DnssecFirstDetail(cx), TestID: "dnssec-first"}
		}},
		servers(cx, get),
		ui.FormRow{TitleFunc: func() string {
			if get().secondary() {
				return locales.OthersStay(cx)
			}
			// What the registrar has now, to find the place to change.
			if old := get().OriginalNameServers; len(old) > 0 {
				return locales.Replacing(cx, i18n.FormatList(cx.Env().Language(), old, i18n.Conjunction, i18n.ShortWidth))
			}
			return locales.AtRegistrar(cx)
		}, TitleStyle: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), Control: o.check(cx, locales.Checking)},
	}}}
}

// verify is setup for a zone whose DNS stays with another provider, where changing the name servers would take the domain away from it.
func (o *overview) verify(cx *core.Scope, get func() Zone) core.Node {
	return ui.FormSection{Title: locales.SetRecord(cx), TestID: "setup", Children: []core.Node{
		kit.Value(cx, locales.RecordName(cx), func() string { return get().VerificationName() }),
		kit.Value(cx, locales.RecordContent(cx), func() string { return get().VerificationKey }),
		ui.FormRow{Title: locales.KeepRecord(cx), TitleStyle: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), Control: o.check(cx, locales.CheckingRecord)},
	}}
}

// check has Cloudflare look at once whether the domain is set up, and then says so.
func (o *overview) check(cx *core.Scope, said func(*core.Scope) string) core.Node {
	return ui.Button{Text: locales.CheckNow(cx), Variant: ui.ButtonSecondary, Busy: o.task.Busy, TestID: "check", OnPress: func() {
		o.task.Run(func(ctx context.Context) error { return o.client.CheckActivation(ctx, o.id) }, func() {
			kit.Notify(o.cx, said(o.cx))
			o.zone.Refetch()
		})
	}}
}

// tiles open the zone's pages.
func (o *overview) tiles(cx *core.Scope, get func() Zone) core.Node {
	var tiles []core.Node
	for _, p := range o.pages {
		tiles = append(tiles, base.Button{Label: p.Title(cx), TestID: "page-" + p.ID, OnPress: func(core.PressEvent) { o.nav.Push(route{zone: core.Untracked(cx, get), page: p.ID}) },
			Style: core.Style{Direction: core.Row, AlignItems: core.AlignCenter, Gap: 10, MinHeight: core.Pt(48), MinWidth: core.Pt(0), Padding: core.Symmetric(0, 12), CornerRadius: ui.RadiusCard, BorderCurve: core.BorderCurveContinuous,
				BorderWidth: 1, BorderColor: ui.ColorLine, Active: &core.Style{Background: core.ColorSurfaceHover}, FocusVisible: ui.FocusRing(2)},
			Children: []core.Node{
				core.Icon{SVGFunc: p.Icon, Style: core.Style{Width: core.Pt(18), Height: core.Pt(18), FlexShrink: core.NoShrink, Color: core.ColorAccent}},
				core.Text{Content: p.Title(cx), MaxLines: 2, Style: ui.TypeLabel.Merge(core.Style{Color: core.ColorText, FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			}})
	}
	return core.View{Style: core.Style{Display: core.DisplayGrid, GridTemplateColumns: "repeat(auto-fit, minmax(140px, 1fr))", Gap: 8}, Children: tiles}
}

func (o *overview) actions(cx *core.Scope, get func() Zone) core.Node {
	q := o.quick
	q.cx.Effect(func() {
		if v, ok := q.setting(SecurityLevel); ok && v.Value != "" && v.Value != UnderAttack {
			o.level = v.Value
		}
	})
	until := func() string {
		if v, _ := q.setting(DevelopmentMode); q.value(DevelopmentMode) == On && !v.Until.IsZero() {
			return locales.Until(cx, kit.Date(cx, v.Until.Local(), "jm"))
		}
		return q.reason(DevelopmentMode)
	}
	return ui.FormSection{Title: locales.QuickActions(cx), Children: []core.Node{
		purgeRow(o.cx, o.client, o.id, o.confirm, locales.PurgeCache(cx), locales.PurgeEverything(cx)),
		ui.FormRow{Title: locales.DevelopmentMode(cx), DetailFunc: until, Control: ui.Switch{Label: locales.DevelopmentMode(cx), Checked: func() bool { return q.value(DevelopmentMode) == On },
			Disabled: func() bool { return q.locked(DevelopmentMode) }, TestID: DevelopmentMode, OnChange: func(on bool) {
				if on {
					q.change(DevelopmentMode, On)
				} else {
					q.change(DevelopmentMode, Off)
				}
			}}},
		q.switchRow(locales.UnderAttack(cx), SecurityLevel, func() bool { return q.value(SecurityLevel) == UnderAttack }, func(on bool) {
			if on {
				q.change(SecurityLevel, UnderAttack)
			} else {
				q.change(SecurityLevel, o.level)
			}
		}),
		ui.FormRow{Title: locales.PauseCloudflare(cx), Control: ui.Switch{Label: locales.PauseCloudflare(cx), Checked: func() bool { return get().Paused }, Disabled: o.task.Busy, TestID: "pause", OnChange: o.pause}},
	}}
}

// pause asks before the site loses Cloudflare's protection, not before it gets it back.
func (o *overview) pause(on bool) {
	var changed Zone
	work := func(ctx context.Context) (err error) {
		changed, err = o.client.SetPaused(ctx, o.id, on)
		return err
	}
	done := func() {
		kit.Settle(o.cx, o.zone, changed)
		o.changed()
	}
	if !on {
		o.task.Run(work, done)
		return
	}
	o.confirm.Ask(locales.PauseTitle(o.cx), locales.PauseText(o.cx), locales.Pause(o.cx), work, done)
}

func (o *overview) details(cx *core.Scope, get func() Zone, waiting func() bool) core.Node {
	return core.Group{
		core.Show{When: func() bool { return !waiting() && !get().partial() && len(get().NameServers) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.NameServers(cx), Children: []core.Node{servers(cx, get)}}
		}},
		ui.FormSection{Title: locales.Details(cx), Children: []core.Node{
			kit.Row(ui.FormRow{Title: locales.Plan(cx), Value: func() string { return plan(get()) }, TestID: "plan", OnPress: func() { o.nav.Push(route{zone: core.Untracked(cx, get), page: plansPage}) }}),
			kit.Value(cx, locales.ZoneId(cx), func() string { return get().ID }),
			ui.FormRow{Title: locales.Added(cx), Value: func() string { return date(cx, get().Created) }},
		}},
	}
}

func (o *overview) menu(cx *core.Scope) core.Node {
	zone := func() Zone { z, _ := o.zone.Get(); return z }
	return kit.More(core.NewSignal(cx, false), locales.More(cx), core.Show{When: func() bool { return zone().Name != "" }, Then: func(cx *core.Scope) core.Node {
		z := core.Untracked(cx, zone)
		return kit.InDashboard(cx, kit.DashZone.In(z.AccountID, z.Name))
	}}, ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete",
		Disabled: func() bool { _, ok := o.zone.Get(); return !ok }, OnSelect: func() {
			z, _ := o.zone.Get()
			text := locales.DeleteText(o.cx)
			if z.partial() {
				text = locales.DeletePartialText(o.cx)
			}
			o.confirm.AskTyped(z.Name, locales.DeleteTitle(o.cx, z.Name), text, kit.DeleteLabel(o.cx),
				func(ctx context.Context) error { return o.client.Delete(ctx, o.id) },
				func() {
					kit.Notify(o.cx, locales.Deleted(o.cx))
					o.changed()
					if o.gone != nil {
						o.gone()
					} else {
						o.zone.Refetch()
					}
				})
		}})
}
