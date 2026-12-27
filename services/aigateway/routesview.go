package aigateway

import (
	"cmp"
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aigateway/locales"
)

// flows is the list of a gateway's dynamic routes.
type flows struct {
	*overview
	gateway string
	routes  *core.Resource[[]DynamicRoute]
}

// newFlows loads once wanted is set, and again whenever a route changes.
func newFlows(cx *core.Scope, o *overview, gateway string, wanted func() bool) *flows {
	return &flows{overview: o, gateway: gateway, routes: kit.NewResource(cx, o.client.session, o.client.accountID+"/"+gateway, func() (int, bool) { return o.routed.Get(), wanted() }, func(ctx context.Context, _ int, _ core.ResourceInfo) ([]DynamicRoute, error) {
		return o.client.Routes(ctx, gateway)
	})}
}

func (f *flows) add() {
	f.nav.Push(route{gateway: Gateway{ID: f.gateway}, writing: &draftOf{gateway: f.gateway}})
}

func (f *flows) view(cx *core.Scope) core.Node {
	return kit.Async[[]DynamicRoute]{Resource: f.routes, IsEmpty: func(l []DynamicRoute) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.Route, Title: locales.NoRoutes(cx), TestID: "no-routes"}, Then: func(cx *core.Scope, get func() []DynamicRoute) core.Node {
		return kit.Table[DynamicRoute]{TestID: "route", Label: locales.Routes(cx), Rows: get, Key: func(r DynamicRoute) string { return r.Name }, OnOpen: func(r DynamicRoute) { f.nav.Push(route{gateway: Gateway{ID: f.gateway}, dynamic: &r}) },
			Columns: []kit.Column[DynamicRoute]{
				{Title: locales.Name(cx), Flex: 1, Compare: kit.ByText(func(r DynamicRoute) string { return r.Name }), Text: func(r DynamicRoute) string { return r.Name }},
				{Title: locales.Models(cx), Flex: 2, Text: func(r DynamicRoute) string { return modelsText(r.Flow) }},
				{Title: locales.Changed(cx), Width: 96, Compare: kit.ByTime(func(r DynamicRoute) time.Time { return r.Modified }), Text: func(r DynamicRoute) string { return kit.Ago(cx, r.Modified) }},
				{Title: locales.Status(cx), Width: 96, Trailing: true, Text: func(r DynamicRoute) string { return liveText(cx, r.Live != "") }, Cell: func(cx *core.Scope, row func() DynamicRoute) core.Node {
					return liveBadge(cx, func() bool { return row().Live != "" })
				}},
			}}
	}}
}

func liveText(cx *core.Scope, live bool) string {
	if live {
		return locales.Live(cx)
	}
	return locales.NotLive(cx)
}

func liveBadge(cx *core.Scope, live func() bool) core.Node {
	return ui.Badge{TextFunc: func() string { return liveText(cx, live()) }, VariantFunc: func() ui.BadgeVariant {
		if live() {
			return ui.BadgeSuccess
		}
		return ui.BadgeNeutral
	}, TestID: "live"}
}

// modelsText names the models of a flow, each once: with arrows for a chain, where one follows another.
func modelsText(flow json.RawMessage) string {
	between := ", "
	if _, ok := ChainOf(flow); ok {
		between = " → "
	}
	var models []string
	for _, s := range Steps(flow) {
		if s.Kind == "model" && s.Model.Model != "" && !slices.Contains(models, s.Model.Model) {
			models = append(models, s.Model.Model)
		}
	}
	return strings.Join(models, between)
}

// steps has a row for each step of a flow.
func (o *overview) steps(cx *core.Scope, title string, flow json.RawMessage) core.Node {
	var rows []core.Node
	for i, s := range Steps(flow) {
		name, says := o.stepText(cx, s)
		rows = append(rows, ui.FormRow{Title: name, Detail: strings.Join(says, " · "), TestID: "step-" + strconv.Itoa(i+1), LeadingWidth: 18,
			Leading: core.Text{Content: kit.Count(cx, float64(i+1)), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})}})
	}
	if len(rows) == 0 {
		rows = append(rows, ui.FormRow{Title: locales.NoSteps(cx)})
	}
	return ui.FormSection{Title: title, Children: rows, TestID: "steps"}
}

// stepText is what a step is called, and what it does.
func (o *overview) stepText(cx *core.Scope, s Step) (name string, says []string) {
	exit := func(name, word string) {
		if i := slices.IndexFunc(s.Next, func(e Exit) bool { return e.Name == name }); i >= 0 {
			says = append(says, exitText(cx, word, s.Next[i].To))
		}
	}
	switch s.Kind {
	case "model":
		says = append(says, o.providerName(s.Model.Provider))
		if s.Model.Timeout > 0 {
			says = append(says, durationText(cx, s.Model.Timeout))
		}
		says = append(says, locales.RetriesOf(cx, s.Model.Retries))
		// Where it ends is what an answer, or the last failure, does anyway.
		for _, e := range s.Next {
			switch {
			case e.To < 0:
			case e.Name == "success":
				says = append(says, exitText(cx, locales.Succeeded(cx), e.To))
			default:
				says = append(says, exitText(cx, locales.Failed(cx), e.To))
			}
		}
		return cmp.Or(s.Model.Model, locales.Model(cx)), says
	case "conditional":
		says = append(says, s.Conditions)
		exit("true", locales.Yes(cx))
		exit("false", locales.No(cx))
		return locales.Condition(cx), says
	case "percentage":
		for _, e := range s.Next {
			says = append(says, exitText(cx, e.Name, e.To))
		}
		return locales.Split(cx), says
	case "rate":
		interval := intervalText(cx, int(s.Window.Seconds()))
		if s.Cost {
			says = append(says, locales.Spend(cx, dollars(s.Limit), interval))
		} else {
			says = append(says, locales.Rate(cx, kit.Count(cx, s.Limit), interval))
		}
		if s.Key != "" {
			says = append(says, locales.ForEach(cx, s.Key))
		}
		exit("success", locales.Within(cx))
		exit("fallback", locales.Over(cx))
		if s.Cost {
			return locales.SpendLimit(cx), says
		}
		return locales.RateLimit(cx), says
	}
	for _, e := range s.Next {
		says = append(says, exitText(cx, e.Name, e.To))
	}
	return s.Kind, says
}

func exitText(cx *core.Scope, name string, to int) string {
	if to < 0 {
		return locales.ExitEnds(cx, name)
	}
	return locales.ExitTo(cx, name, to+1)
}

// flowJSON shows a flow as the API writes it.
func flowJSON(cx *core.Scope, flow json.RawMessage) core.Node {
	text := pretty(flow)
	return core.VStack(core.Style{Gap: 6},
		core.HStack(core.Style{Gap: 4, MinHeight: core.Pt(28)}, core.Text{Content: "JSON", Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium, Padding: core.Symmetric(0, 12)})}, core.Spacer(), kit.CopyButton(cx, "JSON", func() string { return text })),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.All(12)}, Children: []core.Node{
			core.Text{Content: cut(text, shownBytes), Selectable: core.SelectableOn, Style: ui.TypeCode, TestID: "flow-json"}}})
}

// flowPage is a dynamic route: what it does now, and its versions.
type flowPage struct {
	*overview
	cx      *core.Scope
	gateway string
	loaded  *core.Resource[flowState]
	confirm *kit.Confirm
	// known is the route as the list had it.
	known    DynamicRoute
	renaming *core.Signal[bool]
	name     *core.Signal[string]
}

type flowState struct {
	DynamicRoute
	versions []RouteVersion
}

func newFlowPage(cx *core.Scope, o *overview, gateway string, r DynamicRoute) *flowPage {
	return &flowPage{overview: o, cx: cx, gateway: gateway, known: r, confirm: kit.NewConfirm(cx), renaming: core.NewSignal(cx, false), name: core.NewSignal(cx, ""),
		loaded: kit.NewResource(cx, o.client.session, o.client.accountID+"/"+gateway+"/"+r.ID, func() (int, bool) { return o.routed.Get(), true }, func(ctx context.Context, _ int, _ core.ResourceInfo) (flowState, error) {
			now, err := o.client.Route(ctx, gateway, r.ID)
			if err != nil {
				return flowState{}, err
			}
			versions, err := o.client.RouteVersions(ctx, gateway, r.ID)
			return flowState{now, versions}, err
		})}
}

// now is the route as far as it is known.
func (p *flowPage) now() DynamicRoute {
	if s, ok := p.loaded.Get(); ok {
		return s.DynamicRoute
	}
	return p.known
}

// changed loads the routes again.
func (o *overview) changed() { o.routed.Set(o.routed.GetUntracked() + 1) }

func (p *flowPage) remove() {
	now := core.Untracked(p.cx, p.now)
	p.confirm.AskTyped(now.Name, locales.DeleteRouteTitle(p.cx), locales.DeleteRouteText(p.cx, RouteModel(now.Name)), kit.DeleteLabel(p.cx), func(ctx context.Context) error {
		return p.client.DeleteRoute(ctx, p.gateway, p.known.ID)
	}, func() {
		kit.Notify(p.overview.cx, locales.RouteDeleted(p.overview.cx))
		p.changed()
		p.nav.Remove(func(r route) bool { return r.of(p.known.ID) })
	})
}

// edit opens the page that writes another version, which begins as the live one.
func (p *flowPage) edit() {
	now := core.Untracked(p.cx, p.now)
	p.nav.Push(route{gateway: Gateway{ID: p.gateway}, writing: &draftOf{gateway: p.gateway, id: now.ID, name: now.Name, live: now.Live, from: now.Flow}})
}

func (p *flowPage) page(cx *core.Scope, back func()) base.NavPage {
	always := func() bool { return true }
	loaded := func() bool { _, ok := p.loaded.Get(); return ok }
	return kit.Page{TitleFunc: func() string { return p.now().Name }, Back: back, TestID: "route-page",
		Actions: []core.Node{
			kit.Refresh(cx, p.loaded.Loading, p.loaded.Refetch),
			kit.MoreWhile(locales.More(cx), kit.Choice{When: always, Item: kit.InDashboard(cx, kit.DashGateway.In(p.client.accountID, p.gateway))},
				kit.Choice{When: always, Item: ui.MenuItem{Text: locales.Rename(cx), Icon: lucide.Pencil, TestID: "rename", OnSelect: func() {
					p.name.Set(core.Untracked(cx, p.now).Name)
					p.renaming.Set(true)
				}}},
				kit.Choice{When: always, Item: ui.MenuItem{Text: locales.DeleteRoute(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-route", OnSelect: p.remove}}),
			ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, OnPress: p.edit, Disabled: func() bool { return !loaded() }, TestID: "edit-route"},
		},
		Body: core.Group{kit.Async[flowState]{Resource: p.loaded, Then: func(cx *core.Scope, get func() flowState) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				now := get()
				model := RouteModel(now.Name)
				var does core.Node
				if now.Live != "" {
					does = p.steps(cx, locales.LiveVersion(cx), now.Flow)
				} else {
					does = ui.FormSection{Title: locales.LiveVersion(cx), Children: []core.Node{ui.FormRow{Title: locales.NoLive(cx), TestID: "no-live"}}}
				}
				return kit.Scroll(
					ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Model(cx), Detail: model, DetailStyle: ui.TypeCode, Control: kit.CopyButton(cx, locales.Model(cx), func() string { return model }), TestID: "route-model"}}},
					does, p.versions(cx, now))
			})
		}}, p.rename(cx), p.confirm},
	}.Screen(cx)
}

// versionName tells a version from the others.
func versionName(cx *core.Scope, v RouteVersion) string { return cmp.Or(kit.Time(cx, v.Created), v.ID) }

func (p *flowPage) versions(cx *core.Scope, now flowState) core.Node {
	var rows []core.Node
	for _, v := range now.versions {
		live := v.ID == now.Live
		says := func() string {
			switch {
			case live:
				return locales.Live(cx)
			case v.Invalid:
				return locales.Invalid(cx)
			}
			return ""
		}
		row := ui.FormRow{Title: versionName(cx, v), TestID: "version-" + v.ID, OnPress: func() {
			p.nav.Push(route{gateway: Gateway{ID: p.gateway}, version: &versionOf{gateway: p.gateway, route: now.DynamicRoute, version: v}})
		}}
		switch {
		case live:
			row.Control = liveBadge(cx, func() bool { return true })
		case v.Invalid:
			row.Control = ui.Badge{Text: locales.Invalid(cx), Variant: ui.BadgeWarn}
		}
		rows = append(rows, kit.Row(row, says))
	}
	return ui.FormSection{Title: locales.Versions(cx), Children: rows, TestID: "versions"}
}

func (p *flowPage) rename(cx *core.Scope) core.Node {
	name := func() string { return strings.TrimSpace(p.name.Get()) }
	return kit.Form{Open: p.renaming, Title: locales.RenameRoute(cx), TestID: "rename-form", Reload: p.changed,
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), p.name, ui.Input{AutoFocus: true, TestID: "rename-name"}),
			core.Text{ContentFunc: func() string { return locales.RenameText(cx, RouteModel(p.now().Name)) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		},
		Valid: func() bool { return name() != "" && name() != p.now().Name },
		Submit: func() func(ctx context.Context) error {
			to := core.Untracked(cx, name)
			return func(ctx context.Context) error { return p.client.RenameRoute(ctx, p.gateway, p.known.ID, to) }
		},
		Done: func() {
			kit.Notify(p.overview.cx, locales.RouteRenamed(p.overview.cx))
			p.changed()
		}}
}

// versionOf is a version of a route, which was as route has it when the page opened.
type versionOf struct {
	gateway string
	route   DynamicRoute
	version RouteVersion
}

// versionPage is what a version does, and what makes it live.
func (o *overview) versionPage(cx *core.Scope, v *versionOf, back func()) base.NavPage {
	confirm, live := kit.NewConfirm(cx), v.version.ID == v.route.Live
	loaded := kit.NewResource(cx, o.client.session, o.client.accountID+"/"+v.gateway+"/"+v.route.ID+"/"+v.version.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (RouteVersion, error) {
		return o.client.RouteVersion(ctx, v.gateway, v.route.ID, v.version.ID)
	})
	deploy := func() {
		confirm.AskPlain(locales.DeployTitle(cx), locales.DeployText(cx, RouteModel(v.route.Name)), locales.MakeLive(cx), func(ctx context.Context) error {
			return o.client.Deploy(ctx, v.gateway, v.route.ID, v.version.ID)
		}, func() {
			kit.Notify(o.cx, locales.VersionLive(o.cx))
			o.changed()
			o.nav.Remove(func(r route) bool { return r.version == v })
		})
	}
	ready := func() bool { _, ok := loaded.Get(); return ok }
	actions := []core.Node{
		kit.Refresh(cx, loaded.Loading, loaded.Refetch),
		ui.Button{Text: locales.Edit(cx), Variant: ui.ButtonSecondary, Disabled: func() bool { return !ready() }, TestID: "edit-version", OnPress: func() {
			from := core.Untracked(cx, func() RouteVersion { one, _ := loaded.Get(); return one })
			o.nav.Push(route{gateway: Gateway{ID: v.gateway}, writing: &draftOf{gateway: v.gateway, id: v.route.ID, name: v.route.Name, live: v.route.Live, from: from.Flow}})
		}},
	}
	if !live {
		actions = append(actions, ui.Button{Text: locales.MakeLive(cx), Disabled: func() bool { return !ready() }, OnPress: deploy, TestID: "make-live"})
	}
	return kit.Page{Title: versionName(cx, v.version), Back: back, TestID: "version-page", Actions: actions,
		Body: core.Group{kit.Async[RouteVersion]{Resource: loaded, Then: func(cx *core.Scope, get func() RouteVersion) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				flow := get().Flow
				// A phone cuts the title before the time, which tells the versions of a day apart.
				made := core.Show{When: func() bool { return !v.version.Created.IsZero() && cx.Env().Window().Width < kit.CompactWidth }, Then: func(cx *core.Scope) core.Node {
					return ui.FormSection{Children: []core.Node{ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, v.version.Created) }, TestID: "version-time"}}}
				}}
				return kit.Scroll(made, o.steps(cx, v.route.Name, flow), flowJSON(cx, flow))
			})
		}}, confirm},
	}.Screen(cx)
}

// providerName is what a provider is called, the account's own included.
func (o *overview) providerName(slug string) string {
	own, _ := o.customs.Get()
	if i := slices.IndexFunc(own, func(p CustomProvider) bool { return p.Provider().Slug == slug }); i >= 0 {
		return own[i].Name
	}
	return ProviderName(slug)
}

// providers are what a choice of provider offers: those of logs too.
func (o *overview) providers(logs []Log) []Provider {
	own, _ := o.customs.Get()
	return sortedProviders(logs, own)
}
