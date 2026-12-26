package workers

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/sheet"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Workers scripts and opens each: its numbers, live log, deployments, triggers, secrets and code. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the Worker of this name, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the view: the list, or the script it names, opened at a tab, or a build of it, its previews, or one of those; or the account's OpenTelemetry destinations, its dispatch namespaces, or the scripts of one.
type route struct {
	script string
	tab    tab
	// build is the build's ID, and short what its page is called by.
	build, short string
	previews     bool
	preview      *Preview

	destinations, dispatch bool
	namespace              string
}

// page is the view's state.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	scripts *core.Resource[[]Script]
	usage   *core.Resource[Usage]
	query   *core.Signal[string]
	// open are the scripts' pages in the stack, by name, for the pages of their builds and previews above them.
	open map[string]*scriptPage
	// dispatch are the dispatch namespaces, which load once seeDispatch is set.
	dispatch    *core.Resource[[]DispatchNamespace]
	seeDispatch *core.Signal[bool]

	// The dialog names the file that was picked.
	naming *core.Signal[bool]
	name   *core.Signal[string]
	file   *core.Signal[string]
	source []byte
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), open: map[string]*scriptPage{}, naming: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), file: core.NewSignal(cx, "")}
	p.scripts = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Script, error) {
		return client.List(ctx, v.AccountID)
	})
	p.usage = kit.NewResource(cx, v.Session, v.AccountID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Usage, error) {
		return client.Usage(ctx, v.AccountID)
	})
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.scripts, func(s Script) route { return route{script: s.Name} }), func(r route) kit.Item { return kit.Item{ID: r.script, Name: r.script} })
	p.seeDispatch = core.NewSignal(cx, false)
	p.dispatch = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, p.seeDispatch.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]DispatchNamespace, error) {
		return client.DispatchNamespaces(ctx, v.AccountID)
	})
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		switch {
		case r.build != "":
			return p.build(cx, r)
		case r.preview != nil:
			return p.preview(cx, r)
		case r.previews:
			return p.previewList(cx, r)
		case r.destinations:
			return p.destinationList(cx)
		case r.dispatch:
			return p.dispatchList(cx)
		case r.namespace != "":
			return p.dispatched(cx, r.namespace)
		case r.script != "":
			return p.script(cx, r)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
}

// list is the page of all scripts.
func (p *page) list(cx *core.Scope) base.NavPage {
	add := func(id string) core.Node {
		return kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, OnPress: p.pick, TestID: id})
	}
	return kit.Page{Title: locales.Title(cx), TestID: "workers",
		Actions: []core.Node{kit.Refresh(cx, func() bool { return p.scripts.Loading() || p.usage.Loading() }, func() {
			p.scripts.Refetch()
			p.usage.Refetch()
		}), kit.More(core.NewSignal(cx, false), locales.More(cx),
			ui.MenuItem{Text: locales.Destinations(cx), Icon: lucide.Send, TestID: "destinations", OnSelect: func() { p.nav.Push(route{destinations: true}) }},
			ui.MenuItem{Text: locales.DispatchNamespaces(cx), Icon: lucide.Boxes, TestID: "dispatch-namespaces", OnSelect: func() {
				p.seeDispatch.Set(true)
				p.nav.Push(route{dispatch: true})
			}}, p.export(cx), kit.InDashboard(cx, kit.DashWorkers.In(p.AccountID))), add("add")},
		Body: core.Group{
			kit.Async[[]Script]{Resource: p.scripts, IsEmpty: func(l []Script) bool { return len(l) == 0 },
				Empty: kit.Blank{Icon: lucide.Zap, Title: locales.None(cx), TestID: "empty"}, Then: p.table},
			p.create(cx),
		}}.Screen(cx)
}

// shown are the Workers that match the search.
func (p *page) shown() []Script {
	scripts, _ := p.scripts.Get()
	return kit.Filter(scripts, p.query.Get(), func(m kit.Matcher, s Script) bool { return m.MatchOne(s.Name) || m.MatchSlice(s.Handlers) })
}

// export saves them.
func (p *page) export(cx *core.Scope) core.Node {
	return kit.ExportItem(cx, "workers", p.scripts, []string{"name", "handlers", "usage_model", "compatibility_date", "deployed_from", "created", "modified"}, p.shown, func(s Script) []string {
		return []string{s.Name, strings.Join(s.Handlers, " "), s.UsageModel, s.CompatibilityDate, s.DeployedFrom, sheet.Time(s.Created), sheet.Time(s.Modified)}
	})
}

func (p *page) table(cx *core.Scope, _ func() []Script) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	compact := core.NewMemo(cx, func() bool {
		w := width.Get()
		if w == 0 {
			w = cx.Env().Window().Width
		}
		return w < kit.CompactWidth
	})
	// traffic writes a number of the script, in words where no title is over it.
	traffic := func(of func(Traffic) int, words func(n int) string) func(Script) string {
		return func(s Script) string {
			u, ok := p.usage.Get()
			if !ok || p.usage.Err() != nil {
				return ""
			}
			n := of(u.Scripts[s.Name])
			if compact.Get() {
				return words(n)
			}
			return kit.Count(cx, float64(n))
		}
	}
	errorCount := traffic(func(t Traffic) int { return t.Errors }, func(n int) string {
		if n == 0 {
			return ""
		}
		return locales.ErrorCount(cx, n)
	})
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
		core.Dynamic(func(cx *core.Scope) core.Node {
			search, day := kit.Search(cx, p.query, locales.Search(cx)), p.day(cx)
			if compact.Get() {
				return core.Group{kit.Bar(search), core.View{Style: core.Style{FlexShrink: core.NoShrink, Padding: core.Edges{Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}}, Children: []core.Node{day}}}
			}
			return kit.Bar(search, core.Spacer(), core.View{Style: core.Style{MinWidth: core.Pt(300), FlexShrink: core.NoShrink}, Children: []core.Node{day}})
		}),
		kit.Trouble(cx, p.usage.Err, p.usage.Refetch),
		kit.Table[Script]{TestID: "script", Label: locales.Title(cx), Rows: p.shown, Key: func(s Script) string { return s.Name }, OnOpen: func(s Script) { p.nav.Push(route{script: s.Name}) },
			Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[Script]{
				{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(s Script) string { return s.Name }), Text: func(s Script) string { return s.Name }},
				{Title: locales.Handlers(cx), Flex: 1, Text: func(s Script) string { return strings.Join(s.Handlers, ", ") }},
				{Title: locales.RequestsDay(cx), Width: 104, End: true, Compare: kit.ByNumber(func(s Script) int { u, _ := p.usage.Get(); return u.Scripts[s.Name].Requests }), Text: traffic(func(t Traffic) int { return t.Requests }, func(n int) string { return locales.RequestCount(cx, n) })},
				{Title: locales.Errors(cx), Width: 72, End: true, Text: errorCount, Cell: func(cx *core.Scope, row func() Script) core.Node {
					return core.Text{ContentFunc: func() string { return errorCount(row()) }, MaxLines: 1, StyleFunc: func() core.Style {
						style := ui.TypeBody
						if compact.Get() {
							style = ui.TypeCaption
						}
						style.Color = core.ColorTextMuted
						if u, _ := p.usage.Get(); u.Scripts[row().Name].failing() {
							style.Color = core.ColorDanger
						}
						return style
					}}
				}},
				{Title: locales.Modified(cx), Width: 110, Trailing: true, End: true, Compare: kit.ByTime(func(s Script) time.Time { return s.Modified }), Text: func(s Script) string { return kit.Ago(cx, s.Modified) }},
			}},
	}}
}

// failing reports whether errors are more than the odd one: a twentieth of the requests.
func (t Traffic) failing() bool { return t.Errors > 0 && t.Errors*20 >= t.Requests }

// day is today's requests against the Free plan's limit. A token for Workers does not read which plan the account has, so the limit shows for a paid one too.
func (p *page) day(cx *core.Scope) core.Node {
	today := func() int { u, _ := p.usage.Get(); return u.Today }
	caption := ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})
	return core.Show{When: func() bool { return p.usage.Err() == nil }, Then: func(cx *core.Scope) core.Node {
		return core.View{TestID: "usage", Style: core.Style{Gap: 5}, Children: []core.Node{
			core.HStack(core.Style{Gap: 8, JustifyContent: core.JustifySpaceBetween},
				core.Text{Content: locales.RequestsToday(cx), MaxLines: 1, Style: caption},
				core.Text{ContentFunc: func() string {
					if _, ok := p.usage.Get(); !ok {
						return ""
					}
					return locales.AgainstFree(cx, kit.Count(cx, float64(today())), kit.Count(cx, FreeDailyRequests))
				}, MaxLines: 1, TestID: "today", Style: caption.Merge(core.Style{Color: core.ColorText, FontVariant: core.FontTabularNums})}),
			ui.Progress{Label: locales.RequestsToday(cx), TestID: "free-plan", Value: func() float32 { return min(float32(today())*100/FreeDailyRequests, 100) }},
		}}
	}}
}

// usageModel names how a script is billed.
func (p *page) usageModel(model string) string {
	switch model {
	case "standard":
		return locales.Standard(p.cx)
	case "bundled":
		return locales.Bundled(p.cx)
	case "unbound":
		return locales.Unbound(p.cx)
	}
	return model
}

// maxModule bounds the file of a new script, past what Cloudflare takes.
const maxModule = 64 << 20

// pick asks for the module of a new script, then for its name.
func (p *page) pick() {
	p.pickModule(func(name string, source []byte) {
		p.source = source
		p.file.Set(name)
		p.name.Set(scriptName(name))
		p.naming.Set(true)
	})
}

// pickModule asks for a file of a script's code, and hands over its name and content.
func (p *page) pickModule(picked func(name string, source []byte)) {
	p.cx.PickFiles(core.PickFilesOptions{Types: []string{".js", ".mjs"}, TypesName: locales.Modules(p.cx)}, func(files []core.File, err error) {
		if err != nil {
			kit.Fail(p.cx, err)
		}
		if len(files) == 0 {
			return
		}
		name, tooLarge := files[0].Name, locales.TooLarge(p.cx)
		var source []byte
		kit.NewTask(p.cx).Run(func(context.Context) error {
			if files[0].Temporary {
				defer os.Remove(files[0].Path)
			}
			f, err := files[0].Open()
			if err != nil {
				return err
			}
			defer f.Close()
			source, err = io.ReadAll(io.LimitReader(f, maxModule+1))
			if err == nil && len(source) > maxModule {
				err = errors.New(tooLarge)
			}
			return err
		}, func() { picked(name, source) })
	})
}

// scriptName makes a Worker's name of a file's, unless the file has one every project uses.
func scriptName(file string) string {
	name := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '_' {
			return r
		}
		return '-'
	}, strings.ToLower(strings.TrimSuffix(file, path.Ext(file))))
	if name = strings.Trim(name, "-"); name == "index" || name == "worker" || name == "main" {
		return ""
	}
	return name
}

// moduleField names the picked file in a form.
func moduleField(cx *core.Scope, file func() string) core.Node {
	return kit.Field{Label: locales.Module(cx), Control: core.Text{ContentFunc: file, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCode}}
}

// create is the dialog that uploads the picked file.
func (p *page) create(cx *core.Scope) core.Node {
	return kit.Form{Open: p.naming, Title: locales.Add(cx), Action: locales.Create(cx), TestID: "create",
		Reload: p.scripts.Refetch,
		Valid:  func() bool { return strings.TrimSpace(p.name.Get()) != "" },
		Fields: []core.Node{
			moduleField(cx, p.file.Get),
			kit.TextField(locales.Name(cx), p.name, ui.Input{Placeholder: "my-worker", AutoFocus: true, TestID: "create-name"}),
		},
		Submit: func() func(ctx context.Context) error {
			u, taken := Upload{Name: strings.TrimSpace(p.name.GetUntracked()), File: p.file.GetUntracked(), Source: p.source}, locales.Exists(p.cx)
			return func(ctx context.Context) error {
				err := p.client.Create(ctx, p.AccountID, u)
				if errors.Is(err, ErrExists) {
					return errors.New(taken)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.WorkerCreated(p.cx))
			p.scripts.Refetch()
			// Nothing leads to it yet; the triggers are where that starts.
			p.nav.Push(route{script: strings.TrimSpace(p.name.GetUntracked()), tab: tabTriggers})
		}}
}
