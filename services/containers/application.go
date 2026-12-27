package containers

import (
	"cmp"
	"context"
	"maps"
	"slices"
	"strconv"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/containers/locales"
)

// The tabs of an application's page.
const (
	tabOverview  = "overview"
	tabInstances = "instances"
	tabVersions  = "versions"
	tabRollouts  = "rollouts"
)

// detail is an application's page and what its tabs keep while another shows.
type detail struct {
	*page
	cx    *core.Scope
	id    string
	app   *core.Resource[Application]
	tab   *core.Signal[string]
	query *core.Signal[string]
	// Each of these loads as its tab first shows, which seen then has.
	seen      *core.Signal[map[string]bool]
	instances *core.Resource[[]Instance]
	versions  *core.Resource[[]Version]
	rollouts  *core.Resource[[]Rollout]

	limiting *core.Signal[bool]
	limit    *core.Signal[string]
}

func newDetail(p *page, cx *core.Scope, a Application) *detail {
	d := &detail{page: p, cx: cx, id: a.ID, tab: core.NewSignal(cx, tabOverview), query: core.NewSignal(cx, ""), seen: core.NewSignalFunc(cx, map[string]bool{}, nil), limiting: core.NewSignal(cx, false), limit: core.NewSignal(cx, "")}
	d.app = core.NewResourceWithValue(cx, a, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Application, error) {
		return p.client.Application(ctx, p.AccountID, d.id)
	})
	d.instances = kit.NewResource(cx, p.Session, p.AccountID+"/"+d.id, d.when(tabInstances), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Instance, error) {
		return p.client.Instances(ctx, p.AccountID, d.id)
	})
	d.versions = kit.NewResource(cx, p.Session, p.AccountID+"/"+d.id, d.when(tabVersions), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Version, error) {
		return p.client.Versions(ctx, p.AccountID, d.id)
	})
	d.rollouts = kit.NewResource(cx, p.Session, p.AccountID+"/"+d.id, d.when(tabRollouts), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Rollout, error) {
		return p.client.Rollouts(ctx, p.AccountID, d.id)
	})
	return d
}

func (d *detail) when(tab string) func() (struct{}, bool) {
	return func() (struct{}, bool) { return struct{}{}, d.seen.Get()[tab] }
}

func (d *detail) now() Application {
	a, _ := d.app.Get()
	return a
}

func (d *detail) show(tab string) {
	d.query.Set("")
	seen := maps.Clone(d.seen.GetUntracked())
	seen[tab] = true
	d.seen.Set(seen)
	d.tab.Set(tab)
}

// loads are what the tab in front shows, besides the application itself.
func (d *detail) loads(tab string) (loading func() bool, refetch func()) {
	switch tab {
	case tabInstances:
		return d.instances.Loading, d.instances.Refetch
	case tabVersions:
		return d.versions.Loading, d.versions.Refetch
	case tabRollouts:
		return d.rollouts.Loading, d.rollouts.Refetch
	}
	return func() bool { return false }, func() {}
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	option := func(tab, label string) ui.Option[string] {
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
	}
	tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: d.tab.Get, OnChange: d.show, Label: locales.Application(cx), TestID: "app-tabs", Options: []ui.Option[string]{
		option(tabOverview, locales.Overview(cx)), option(tabInstances, locales.Instances(cx)), option(tabVersions, locales.Versions(cx)), option(tabRollouts, locales.Rollouts(cx))}}
	body := core.VStack(ui.FillRest, kit.Strip(cx, tabs), core.Dynamic(func(cx *core.Scope) core.Node {
		switch d.tab.Get() {
		case tabInstances:
			return d.instancesView(cx)
		case tabVersions:
			return d.versionsView(cx)
		case tabRollouts:
			return d.rolloutsView(cx)
		}
		return d.overview(cx)
	}))
	loading := func() bool { more, _ := d.loads(d.tab.Get()); return d.app.Loading() || more() }
	refresh := func() {
		d.app.Refetch()
		_, more := d.loads(d.tab.GetUntracked())
		more()
	}
	return kit.Page{TitleFunc: func() string { return d.now().Name }, Back: func() { d.nav.Pop(1) }, TestID: "app-page", Body: core.Group{body, d.limitForm(cx)},
		Actions: []core.Node{kit.Refresh(cx, loading, refresh), kit.DashboardMenu(cx, kit.DashContainers.In(d.AccountID))}}.Screen(cx)
}

func (d *detail) overview(cx *core.Scope) core.Node {
	return kit.Async[Application]{Resource: d.app, Then: func(cx *core.Scope, get func() Application) core.Node {
		row := func(title string, value func() string) core.Node { return ui.FormRow{Title: title, Value: value} }
		// Its processors, memory and disk are too long to stand beside the title on a phone.
		size := func() string { a := get(); return sizeText(cx, a.Type, a.CPU, a.Memory, a.Disk) }
		return kit.Scroll(
			core.Show{When: func() bool { return len(get().Problems) > 0 }, Then: func(cx *core.Scope) core.Node {
				return core.Dynamic(func(cx *core.Scope) core.Node { return problems(cx, get().Problems) })
			}},
			ui.FormSection{Children: []core.Node{
				core.Show{When: func() bool { return conditionText(cx, get()) != "" }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.Health(cx), Control: health(cx, get)}
				}},
				row(locales.Running(cx), func() string { return kit.Count(cx, float64(get().Running)) }),
				core.Show{When: func() bool { return get().Policy != ByObject }, Then: func(cx *core.Scope) core.Node { return d.limitRow(cx, get) }},
				row(locales.StartedBy(cx), func() string { return policyText(cx, get().Policy) }),
				core.Show{When: func() bool { return get().Version > 0 }, Then: func(cx *core.Scope) core.Node {
					return row(locales.Version(cx), func() string { return kit.Count(cx, float64(get().Version)) })
				}},
				core.Show{When: func() bool { a := get(); return a.CPU == 0 && a.Memory == 0 && a.Disk == 0 }, Then: func(*core.Scope) core.Node {
					return row(locales.Size(cx), size)
				}, Else: func(*core.Scope) core.Node { return ui.FormRow{Title: locales.Size(cx), DetailFunc: size} }},
				row(locales.Logs(cx), func() string { return kit.OnOff(cx, get().Logs) }),
				row(locales.Created(cx), func() string { return kit.Time(cx, get().Created) }),
				row(locales.Changed(cx), func() string { return kit.Time(cx, get().Updated) }),
			}},
			ui.FormSection{Children: []core.Node{
				long(cx, locales.Image(cx), func() string { return get().Image }),
				long(cx, locales.ApplicationId(cx), func() string { return get().ID }),
				core.Show{When: func() bool { return get().Namespace != "" }, Then: func(cx *core.Scope) core.Node {
					return long(cx, locales.NamespaceId(cx), func() string { return get().Namespace })
				}},
			}},
		)
	}}
}

// long is a row of an address or ID to copy, under its title where it has room on a phone.
func long(cx *core.Scope, title string, text func() string) core.Node {
	return ui.FormRow{Title: title, Below: core.Text{ContentFunc: text, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}, Control: kit.CopyButton(cx, title, text)}
}

// problems are what keeps instances from running, the last first.
func problems(cx *core.Scope, list []Problem) core.Node {
	list = slices.Clone(list)
	slices.SortStableFunc(list, func(a, b Problem) int { return b.At.Compare(a.At) })
	rows := make([]core.Node, len(list))
	for i, p := range list {
		rows[i] = ui.FormRow{Title: p.Name, Detail: p.Message, DetailStyle: core.Style{Color: core.ColorDanger}, Control: kit.Aside(func() string { return kit.Ago(cx, p.At) })}
	}
	return core.View{TestID: "problems", Children: []core.Node{ui.FormSection{Title: locales.Problems(cx), Children: rows}}}
}

func policyText(cx *core.Scope, p Policy) string {
	switch p {
	case Scheduled:
		return "Cloudflare"
	case ByObject:
		return locales.DurableObject(cx)
	}
	return string(p)
}

// limitRow shows how many instances may run, with a button to change it.
func (d *detail) limitRow(cx *core.Scope, app func() Application) core.Node {
	row := ui.FormRow{Title: locales.Limit(cx), TestID: "limit", Value: func() string {
		if app().Limit == 0 {
			return "–"
		}
		return kit.Count(cx, float64(app().Limit))
	}}
	if !kit.ReadOnlyKey.Use(cx) {
		row.Control = ui.IconButton{Icon: lucide.Pencil, Label: locales.ChangeLimit(cx), TestID: "change-limit", OnPress: func() {
			d.limit.Set("")
			if n := core.Untracked(cx, app).Limit; n > 0 {
				d.limit.Set(strconv.Itoa(n))
			}
			d.limiting.Set(true)
		}}
	}
	return row
}

func (d *detail) limitForm(cx *core.Scope) core.Node {
	// value is the number typed, 0 for anything else.
	value := func() int { n, _ := input.Number(d.limit.Get()); return max(n, 0) }
	var saved Application
	return kit.Form{Open: d.limiting, Title: locales.ChangeLimit(cx), Action: kit.SaveLabel(cx), TestID: "limit-form", Reload: d.app.Refetch,
		Fields: []core.Node{
			kit.TextField(locales.Limit(cx), d.limit, ui.Input{AutoFocus: true, KeyboardType: core.KeyboardNumber, TestID: "limit-value", Invalid: func() bool { return d.limit.Get() != "" && value() == 0 }}),
			core.Text{Content: locales.LimitNote(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		},
		Valid: func() bool { return value() > 0 && value() != d.now().Limit },
		Submit: func() func(ctx context.Context) error {
			limit := core.Untracked(cx, value)
			return func(ctx context.Context) (err error) {
				saved, err = d.client.SetLimit(ctx, d.AccountID, d.id, limit)
				return err
			}
		},
		Done: func() {
			kit.Notify(d.page.cx, locales.LimitSaved(d.page.cx))
			kit.Settle(d.cx, d.app, saved)
			d.apps.Refetch()
		}}
}

// stateText is an instance's state, in the API's own word for one newer than this package.
func stateText(cx *core.Scope, state string) string {
	switch state {
	case "provisioning":
		return locales.StateProvisioning(cx)
	case "running":
		return locales.StateRunning(cx)
	case "failed":
		return locales.StateFailed(cx)
	case "stopping":
		return locales.StateStopping(cx)
	case "stopped":
		return locales.StateStopped(cx)
	case "unhealthy":
		return locales.Unhealthy(cx)
	case "inactive":
		return locales.StateInactive(cx)
	case "unknown":
		return locales.StateUnknown(cx)
	}
	return state
}

func stateBadge(cx *core.Scope, i func() Instance) core.Node {
	return ui.Badge{TextFunc: func() string { return stateText(cx, i().State) }, VariantFunc: func() ui.BadgeVariant {
		switch i().State {
		case "running":
			return ui.BadgeSuccess
		case "failed", "unhealthy":
			return ui.BadgeDanger
		case "provisioning":
			return ui.BadgeAccent
		}
		return ui.BadgeNeutral
	}}
}

func (d *detail) instancesView(cx *core.Scope) core.Node {
	return kit.Async[[]Instance]{Resource: d.instances, IsEmpty: func(l []Instance) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Box, Title: locales.NoInstances(cx), TestID: "no-instances"},
		Then: func(cx *core.Scope, get func() []Instance) core.Node {
			shown := func() []Instance {
				q := d.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(i Instance) bool {
					return !kit.Matches(q, i.Name, i.ID, i.Location, i.Region, stateText(cx, i.State))
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, d.query, locales.FilterInstances(cx))),
				kit.Table[Instance]{TestID: "instance", Label: locales.Instances(cx), Rows: shown, Key: func(i Instance) string { return i.ID }, OnOpen: func(i Instance) { d.nav.Push(route{instance: &i}) }, Empty: noMatch(cx),
					Columns: []kit.Column[Instance]{
						{Title: locales.Name(cx), Flex: 3, Compare: kit.ByText(func(i Instance) string { return cmp.Or(i.Name, i.ID) }), Text: func(i Instance) string { return cmp.Or(i.Name, i.ID) }},
						{Title: locales.Location(cx), Flex: 1, Text: func(i Instance) string { return i.Location }},
						{Title: locales.Started(cx), Width: 110, Compare: kit.ByTime(func(i Instance) time.Time { return i.Started }), Text: func(i Instance) string { return kit.Ago(cx, i.Started) }},
						{Title: locales.State(cx), Width: 104, Trailing: true, Text: func(i Instance) string { return stateText(cx, i.State) }, Cell: stateBadge},
					}})
		}}
}

// instance is the page of an instance as the list had it.
func (p *page) instance(cx *core.Scope, i Instance) base.NavPage {
	row := func(title string, value func() string) core.Node { return ui.FormRow{Title: title, Value: value} }
	rows := []core.Node{ui.FormRow{Title: locales.State(cx), Control: stateBadge(cx, func() Instance { return i })}}
	if i.Exit != nil {
		rows = append(rows, row(locales.ExitCode(cx), func() string { return strconv.Itoa(*i.Exit) }))
	}
	if i.Location != "" {
		rows = append(rows, row(locales.Location(cx), func() string { return i.Location }), row(locales.Region(cx), func() string { return i.Region }))
	}
	rows = append(rows, ui.FormRow{Title: locales.Size(cx), Detail: sizeText(cx, "", i.CPU, i.Memory, i.Disk)})
	if !i.Started.IsZero() {
		rows = append(rows, row(locales.Started(cx), func() string { return kit.Time(cx, i.Started) }))
	}
	rows = append(rows, row(locales.StateSince(cx), func() string { return kit.Time(cx, i.Changed) }))
	return kit.Page{Title: cmp.Or(i.Name, i.ID), Back: func() { p.nav.Pop(1) }, TestID: "instance-page", Actions: []core.Node{kit.DashboardMenu(cx, kit.DashContainers.In(p.AccountID))},
		Body: kit.Scroll(ui.FormSection{Children: rows}, ui.FormSection{Children: []core.Node{long(cx, locales.Image(cx), func() string { return i.Image }), long(cx, locales.InstanceId(cx), func() string { return i.ID })}})}.Screen(cx)
}

func (d *detail) versionsView(cx *core.Scope) core.Node {
	return kit.Async[[]Version]{Resource: d.versions, Then: func(cx *core.Scope, get func() []Version) core.Node {
		return kit.Table[Version]{TestID: "version", Label: locales.Versions(cx), Rows: get, Key: func(v Version) string { return strconv.Itoa(v.Number) }, Empty: kit.Blank{Icon: lucide.Layers, Title: locales.NoVersions(cx), TestID: "no-versions"},
			Columns: []kit.Column[Version]{
				{Title: locales.Version(cx), Width: 90, Text: func(v Version) string { return kit.Count(cx, float64(v.Number)) }},
				{Title: locales.Image(cx), Flex: 3, Mono: true, Text: func(v Version) string { return d.short(v.Image) }},
				{Title: locales.Size(cx), Flex: 1, Wide: true, Text: func(v Version) string { return v.Type }},
				{Title: locales.Share(cx), Width: 110, Trailing: true, End: true, Text: func(v Version) string { return locales.Percent(cx, kit.Decimal(cx, v.Share)) }},
			}}
	}}
}

// rolloutText is a rollout's state, in the API's own word for one newer than this package.
func rolloutText(cx *core.Scope, state string) string {
	switch state {
	case "pending":
		return locales.Pending(cx)
	case "progressing":
		return locales.Progressing(cx)
	case "completed":
		return locales.Completed(cx)
	case "reverted":
		return locales.Reverted(cx)
	case "replaced":
		return locales.Replaced(cx)
	}
	return state
}

func (d *detail) rolloutsView(cx *core.Scope) core.Node {
	return kit.Async[[]Rollout]{Resource: d.rollouts, Then: func(cx *core.Scope, get func() []Rollout) core.Node {
		return kit.Table[Rollout]{TestID: "rollout", Label: locales.Rollouts(cx), Rows: get, Key: func(r Rollout) string { return r.ID }, Empty: kit.Blank{Icon: lucide.Milestone, Title: locales.NoRollouts(cx), TestID: "no-rollouts"},
			Columns: []kit.Column[Rollout]{
				{Title: locales.Version(cx), Flex: 1, Text: func(r Rollout) string {
					return locales.FromTo(cx, kit.Count(cx, float64(r.From)), kit.Count(cx, float64(r.To)))
				}},
				{Title: locales.Description(cx), Flex: 2, Wide: true, Text: func(r Rollout) string { return r.Description }},
				{Title: locales.Progress(cx), Flex: 2, Text: func(r Rollout) string {
					return locales.UpdatedOf(cx, kit.Count(cx, float64(r.Updated)), kit.Count(cx, float64(r.Instances)))
				}},
				{Title: locales.Started(cx), Width: 110, Text: func(r Rollout) string { return kit.Ago(cx, r.Created) }},
				{Title: locales.State(cx), Width: 110, Trailing: true, Text: func(r Rollout) string { return rolloutText(cx, r.State) }, Cell: func(cx *core.Scope, row func() Rollout) core.Node {
					return ui.Badge{TextFunc: func() string { return rolloutText(cx, row().State) }, VariantFunc: func() ui.BadgeVariant {
						switch row().State {
						case "completed":
							return ui.BadgeSuccess
						case "pending", "progressing":
							return ui.BadgeAccent
						case "reverted":
							return ui.BadgeWarn
						}
						return ui.BadgeNeutral
					}}
				}},
			}}
	}}
}
