package webanalytics

import (
	"context"
	"math"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/webanalytics/locales"
)

// detail is a site's page.
type detail struct {
	*page
	cx      *core.Scope
	id      string
	made    bool
	site    *core.Resource[Site]
	metrics *kit.Metrics
	// The two datasets are asked apart: what one lacks takes nothing from the other.
	traffic *core.Resource[Traffic]
	vitals  *core.Resource[Vitals]
	// refreshes counts how often the user asked for the numbers again, which each part of the breakdown loads by itself.
	refreshes *core.Signal[int]
	// rules is nil for a site outside Cloudflare, which has none.
	rules *core.Resource[[]Rule]
	rule  ruleForm
}

func newDetail(p *page, cx *core.Scope, r route) *detail {
	d := &detail{page: p, cx: cx, id: r.site.ID, made: r.made, metrics: kit.NewMetrics(cx), refreshes: core.NewSignal(cx, 0), rule: newRuleForm(cx)}
	d.site = core.NewResourceWithValue(cx, r.site, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Site, error) {
		return p.client.Get(ctx, p.AccountID, d.id)
	})
	period := func() (Period, bool) { return Period(d.metrics.Period.Get()), true }
	d.traffic = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Traffic, error) {
		return p.client.Traffic(ctx, p.AccountID, d.id, at)
	})
	d.vitals = core.NewResource(cx, period, func(ctx context.Context, at Period, _ core.ResourceInfo) (Vitals, error) {
		return p.client.Vitals(ctx, p.AccountID, d.id, at)
	})
	if r.site.ZoneID != "" && r.site.RulesetID != "" {
		d.rules = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Rule, error) {
			return p.client.Rules(ctx, p.AccountID, r.site.RulesetID)
		})
	}
	count := func(cx *core.Scope, v float64) string { return kit.Count(cx, v) }
	number := func(id string, title func(cx *core.Scope) string, of func(Traffic) ([]float64, float64)) kit.Metric {
		return kit.Metric{ID: id, Title: title, Text: count, Whole: true, Color: core.ColorAccent,
			Total: kit.TotalOf(d.traffic, func(t Traffic) (float64, bool) { _, total := of(t); return total, true }),
			Body: kit.BodyOf(d.traffic, func(t Traffic) (kit.Series, bool) {
				values, total := of(t)
				return kit.Series{Hourly: t.Period == Last24Hours, Times: t.Times, Values: values}, total > 0
			})}
	}
	d.metrics.All = []kit.Metric{
		number("visits", func(cx *core.Scope) string { return locales.Visits(cx) }, func(t Traffic) ([]float64, float64) { return t.Visits, t.TotalVisits }),
		number("views", func(cx *core.Scope) string { return locales.Views(cx) }, func(t Traffic) ([]float64, float64) { return t.Views, t.TotalViews }),
	}
	for v, id := range []string{"lcp", "inp", "cls"} {
		v := Vital(v)
		d.metrics.All = append(d.metrics.All, kit.Metric{ID: id, Title: func(*core.Scope) string { return v.short() }, Text: v.text, Color: core.ColorAccent,
			Total: kit.TotalOf(d.vitals, func(all Vitals) (float64, bool) { return all.Of[v].P75, !math.IsNaN(all.Of[v].P75) }),
			Body: kit.BodyOf(d.vitals, func(all Vitals) (kit.Series, bool) {
				return kit.Series{Hourly: all.Period == Last24Hours, Times: all.Times, Values: all.Of[v].Points}, !math.IsNaN(all.Of[v].P75)
			})})
	}
	return d
}

// short is what v is called where there is no room for its name.
func (v Vital) short() string { return [...]string{"LCP", "INP", "CLS"}[v] }

func (v Vital) name(cx *core.Scope) string {
	switch v {
	case LCP:
		return locales.Lcp(cx)
	case INP:
		return locales.Inp(cx)
	}
	return locales.Cls(cx)
}

// text writes a value of v, which is NaN for an hour or a day without one.
func (v Vital) text(cx *core.Scope, value float64) string {
	lang := cx.Env().Language()
	switch {
	case math.IsNaN(value):
		return "—"
	case v == LCP:
		return i18n.FormatUnit(lang, math.Round(value/10)/100, "second", i18n.ShortWidth)
	case v == INP:
		return i18n.FormatUnit(lang, math.Round(value), "millisecond", i18n.ShortWidth)
	}
	return i18n.FormatNumberWith(lang, value, i18n.NumberOptions{MaxFraction: 3})
}

func (d *detail) now() Site {
	s, _ := d.site.Get()
	return s
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	body := core.Group{kit.Async[Site]{Resource: d.site, Then: func(cx *core.Scope, _ func() Site) core.Node { return d.sections(cx) }}, d.ruleDialog(cx)}
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "site-page",
		Actions: []core.Node{kit.Refresh(cx, d.loading, d.refetch), d.menu(cx)}}.Screen(cx)
}

func (d *detail) loading() bool {
	return d.site.Loading() || d.traffic.Loading() || d.vitals.Loading() || d.rules != nil && d.rules.Loading()
}

func (d *detail) refetch() {
	d.site.Refetch()
	d.traffic.Refetch()
	d.vitals.Refetch()
	d.refreshes.Set(d.refreshes.GetUntracked() + 1)
	if d.rules != nil {
		d.rules.Refetch()
	}
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx), kit.InDashboard(cx, kit.DashWebAnalytics.In(d.AccountID)),
		ui.MenuItem{Text: locales.DeleteSite(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			name := core.Untracked(cx, d.now).Name
			d.confirm.AskTyped(name, locales.DeleteTitle(d.cx, name), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx),
				func(ctx context.Context) error { return d.client.Delete(ctx, d.AccountID, d.id) }, func() {
					kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
					d.sites.Refetch()
					d.nav.Remove(func(r route) bool { return r.site.ID == d.id })
				})
		}},
	)
}

func (d *detail) sections(cx *core.Scope) core.Node {
	code := core.Show{When: func() bool { return d.now().Setup == Manual }, Then: func(cx *core.Scope) core.Node {
		return snippet(cx, locales.Snippet(cx), "snippet", func() string { return d.now().Snippet() })
	}}
	settings := ui.FormSection{Title: locales.Settings(cx), Children: []core.Node{
		ui.FormRow{Title: locales.Setup(cx), Value: func() string { return setupText(cx, d.now().Setup) }, TestID: "setup"},
		ui.FormRow{Title: locales.Added(cx), Value: func() string { return kit.Time(cx, d.now().Created) }},
		kit.Value(cx, locales.SiteID(cx), func() string { return d.now().ID }),
	}}
	numbers := []core.Node{d.metrics, d.vitalRows(cx), d.breakdown(cx)}
	about := []core.Node{code}
	if d.rules != nil {
		about = append(about, d.ruleSection(cx))
	}
	about = append(about, settings)
	if d.made {
		// It has no visitors before its pages have the snippet.
		return kit.Scroll(append(about, numbers...)...)
	}
	return kit.Scroll(append(numbers, about...)...)
}

// vitalRows rates the Core Web Vitals of the metrics' period.
func (d *detail) vitalRows(cx *core.Scope) core.Node {
	some := func() bool {
		all, ok := d.vitals.Get()
		if !ok || d.vitals.State() == core.ResourceErrored {
			return false
		}
		for _, m := range all.Of {
			if !math.IsNaN(m.P75) {
				return true
			}
		}
		return false
	}
	return core.Show{When: some, Then: func(cx *core.Scope) core.Node {
		var rows []core.Node
		for v := range vitals {
			p75 := func() float64 { all, _ := d.vitals.Get(); return all.Of[v].P75 }
			rows = append(rows, ui.FormRow{Title: v.name(cx), TestID: "vital-" + v.short(), Control: core.HStack(core.Style{Gap: 10, FlexShrink: core.NoShrink},
				kit.Aside(func() string { return v.text(cx, p75()) }),
				core.Show{When: func() bool { return !math.IsNaN(p75()) }, Then: func(cx *core.Scope) core.Node {
					return ui.Badge{TextFunc: func() string { return ratingText(cx, v.Rate(p75())) }, VariantFunc: func() ui.BadgeVariant {
						return [...]ui.BadgeVariant{Good: ui.BadgeSuccess, NeedsImprovement: ui.BadgeWarn, Poor: ui.BadgeDanger}[v.Rate(p75())]
					}}
				}})})
		}
		return ui.FormSection{Title: locales.Vitals(cx), Footer: locales.Percentile(cx), Children: rows, TestID: "vitals"}
	}}
}

func ratingText(cx *core.Scope, r Rating) string {
	switch r {
	case Good:
		return locales.Good(cx)
	case NeedsImprovement:
		return locales.NeedsImprovement(cx)
	}
	return locales.Poor(cx)
}

// snippet is code to copy under its title.
func snippet(cx *core.Scope, title, testID string, code func() string) core.Node {
	return core.VStack(core.Style{Gap: 6}, core.HStack(core.Style{Gap: 8, Padding: core.Edges{Left: 12}},
		core.Text{Content: title, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer(), kit.CopyButton(cx, title, code)),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
			editor.Editor{Value: code, LanguageFunc: func() string { return "html" }, ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 1, MaxRows: 40, ScrollBeyondLastLine: -1, Label: title, TestID: testID},
		}})
}
