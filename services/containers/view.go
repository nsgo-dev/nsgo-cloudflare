package containers

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/containers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's container applications and the images they run, with a page for each application. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the application with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// The tabs of the first page.
const (
	tabApplications = "applications"
	tabImages       = "images"
)

// route is a page of the stack: the first one without an application, else the application's own, or that of one of its instances.
type route struct {
	app      Application
	instance *Instance
}

// page is the view's state.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	tab    *core.Signal[string]
	apps   *core.Resource[[]Application]
	// images load once their tab first shows, which wanted then says: reading them has Cloudflare make a password.
	images *core.Resource[[]Image]
	wanted *core.Signal[bool]
	// query is the search of the tab in front.
	query   *core.Signal[string]
	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabApplications), wanted: core.NewSignal(cx, false), query: core.NewSignal(cx, ""), confirm: kit.NewConfirm(cx)}
	p.apps = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Application, error) {
		return p.client.Applications(ctx, v.AccountID)
	})
	p.images = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, p.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Image, error) {
		return p.client.Images(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.apps, func(a Application) route { return route{app: a} }), func(r route) kit.Item { return kit.Item{ID: r.app.ID, Name: r.app.Name} })
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.instance != nil:
			return p.instance(cx, *r.instance)
		case r.app.ID != "":
			return newDetail(p, cx, r.app).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.first(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.confirm}}
}

func (p *page) first(cx *core.Scope) base.NavPage {
	var body core.Node = core.Dynamic(func(cx *core.Scope) core.Node {
		if p.tab.Get() == tabImages {
			return p.imagesView(cx)
		}
		return p.applicationsView(cx)
	})
	// The registry's password is made by a request that a read-only session does not send.
	if !p.Session.ReadOnly() {
		option := func(tab, label string) ui.Option[string] {
			return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab}
		}
		tabs := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{option(tabApplications, locales.Applications(cx)), option(tabImages, locales.Images(cx))}, OnChange: func(tab string) {
			p.query.Set("")
			p.wanted.Set(p.wanted.GetUntracked() || tab == tabImages)
			p.tab.Set(tab)
		}}
		body = core.VStack(ui.FillRest, kit.Strip(cx, tabs), body)
	}
	loading := func() bool { return p.apps.Loading() || p.tab.Get() == tabImages && p.images.Loading() }
	refresh := func() {
		p.apps.Refetch()
		if p.tab.GetUntracked() == tabImages {
			p.images.Refetch()
		}
	}
	return kit.Page{Title: locales.Title(cx), TestID: "containers", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), kit.DashboardMenu(cx, kit.DashContainers.In(p.AccountID))}}.Screen(cx)
}

func (p *page) applicationsView(cx *core.Scope) core.Node {
	return kit.Async[[]Application]{Resource: p.apps, IsEmpty: func(l []Application) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Container, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Application) core.Node {
			shown := func() []Application {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(a Application) bool { return !kit.Matches(q, a.Name, a.ID, a.Image) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Application]{TestID: "app", Label: locales.Applications(cx), Rows: shown, Key: func(a Application) string { return a.ID }, OnOpen: func(a Application) { p.nav.Push(route{app: a}) }, Empty: noMatch(cx),
					Columns: []kit.Column[Application]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(a Application) string { return a.Name }), Text: func(a Application) string { return a.Name }},
						{Title: locales.Image(cx), Flex: 3, Wide: true, Mono: true, Text: func(a Application) string { return p.short(a.Image) }},
						{Title: locales.Running(cx), Width: 110, Text: func(a Application) string { return runningText(cx, a) }},
						{Title: locales.Changed(cx), Width: 110, Wide: true, Compare: kit.ByTime(func(a Application) time.Time { return a.Updated }), Text: func(a Application) string { return kit.Ago(cx, a.Updated) }},
						{Title: locales.Health(cx), Width: 104, Trailing: true, Text: func(a Application) string { return conditionText(cx, a) }, Cell: health},
					}})
		}}
}

func noMatch(cx *core.Scope) core.Node {
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
}

// short is an image's address without what all of the account's have in common.
func (p *page) short(image string) string {
	return strings.TrimPrefix(image, registry+"/"+p.AccountID+"/")
}

// runningText says how many instances run, and of how many when there is a limit.
func runningText(cx *core.Scope, a Application) string {
	n := kit.Count(cx, float64(a.Running))
	if a.Limit > 0 && a.Policy != ByObject {
		return locales.RunningOf(cx, n, kit.Count(cx, float64(a.Limit)))
	}
	return locales.RunningNow(cx, n)
}

// conditionText says how an application does, in the API's own word for one newer than this package. Without a word it is what its problems say.
func conditionText(cx *core.Scope, a Application) string {
	switch a.Condition {
	case Healthy:
		return locales.Healthy(cx)
	case Degraded:
		return locales.Degraded(cx)
	case Unhealthy:
		return locales.Unhealthy(cx)
	case Pending:
		return locales.Pending(cx)
	case "":
		if len(a.Problems) > 0 {
			return locales.Failing(cx)
		}
	}
	return string(a.Condition)
}

// health is the badge of how an application does, or nothing while Cloudflare does not say.
func health(cx *core.Scope, app func() Application) core.Node {
	return core.Show{When: func() bool { return conditionText(cx, app()) != "" }, Then: func(cx *core.Scope) core.Node {
		return ui.Badge{TextFunc: func() string { return conditionText(cx, app()) }, TestID: "health", VariantFunc: func() ui.BadgeVariant {
			switch app().Condition {
			case Healthy:
				return ui.BadgeSuccess
			case Degraded:
				return ui.BadgeWarn
			case Unhealthy, "":
				return ui.BadgeDanger
			case Pending:
				return ui.BadgeAccent
			}
			return ui.BadgeNeutral
		}}
	}}
}

func (p *page) imagesView(cx *core.Scope) core.Node {
	// used names the applications that run an image.
	used := func(i Image) string {
		var names []string
		apps, _ := p.apps.Get()
		for _, a := range apps {
			if a.Image == i.Address(p.AccountID) {
				names = append(names, a.Name)
			}
		}
		return strings.Join(names, ", ")
	}
	remove := func(i Image) { p.deleteImage(i, core.Untracked(cx, func() string { return used(i) })) }
	images := kit.Async[[]Image]{Resource: p.images, IsEmpty: func(l []Image) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Package, Title: locales.NoImages(cx), TestID: "no-images"},
		Then: func(cx *core.Scope, get func() []Image) core.Node {
			shown := func() []Image {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(i Image) bool { return !kit.Matches(q, i.Ref(), used(i)) })
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterImages(cx))),
				kit.Table[Image]{TestID: "image", Label: locales.Images(cx), Rows: shown, Key: Image.Ref, Empty: noMatch(cx),
					Acts: func(i Image) []kit.Act { return []kit.Act{{Label: kit.DeleteLabel(cx), Do: func() { remove(i) }}} },
					Columns: []kit.Column[Image]{
						{Title: locales.Image(cx), Flex: 3, Mono: true, Compare: kit.ByText(Image.Ref), Text: Image.Ref},
						{Title: locales.UsedBy(cx), Flex: 2, Text: used},
						{Width: 40, Trailing: true, End: true, Cell: func(cx *core.Scope, row func() Image) core.Node {
							return ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.DeleteNamed(cx, row().Ref()) }, TestID: "delete-image", OnPress: func() { remove(core.Untracked(cx, row)) }}
						}},
					}})
		}}
	// Without the applications an image that runs would look like one that nothing uses.
	return kit.Async[[]Application]{Resource: p.apps, Then: func(*core.Scope, func() []Application) core.Node { return images }}
}

// deleteImage asks first. used names the applications that run the image, whose next instances could not start.
func (p *page) deleteImage(i Image, used string) {
	// A Durable Object can name the image it starts, which no application then has.
	text := locales.DeleteUnlistedText(p.cx)
	if used != "" {
		text = kit.Sentences(locales.DeleteUsedText(p.cx, used), locales.DeleteImageText(p.cx))
	}
	freed := false
	p.confirm.Ask(locales.DeleteTitle(p.cx, i.Ref()), text, kit.DeleteLabel(p.cx), func(ctx context.Context) (err error) {
		freed, err = p.client.DeleteImage(ctx, p.AccountID, i)
		return err
	}, func() {
		if freed {
			kit.Notify(p.cx, locales.ImageDeleted(p.cx))
		} else {
			kit.Notify(p.cx, locales.ImageNotFreed(p.cx))
		}
		list := core.Untracked(p.cx, func() []Image { l, _ := p.images.Get(); return slices.Clone(l) })
		kit.Settle(p.cx, p.images, slices.DeleteFunc(list, func(o Image) bool { return o == i }))
	})
}

// sizeText is what an application or an instance runs on: a type by its name, and what is known of the rest.
func sizeText(cx *core.Scope, kind string, cpu float64, memory, disk int64) string {
	var parts []string
	if kind != "" {
		parts = append(parts, kind)
	}
	if cpu > 0 {
		parts = append(parts, locales.Cpu(cx, i18n.FormatNumberWith(cx.Env().Language(), cpu, i18n.NumberOptions{MaxFraction: 4})))
	}
	if memory > 0 {
		parts = append(parts, locales.MemoryOf(cx, kit.Bytes(cx, float64(memory))))
	}
	if disk > 0 {
		parts = append(parts, locales.DiskOf(cx, kit.Bytes(cx, float64(disk))))
	}
	return cmp.Or(strings.Join(parts, " · "), "–")
}
