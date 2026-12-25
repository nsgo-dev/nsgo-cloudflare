package workers

import (
	"context"
	"errors"
	"io"
	"os"
	"path"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists an account's Workers scripts and opens each: its numbers, live log, deployments, triggers, secrets and code. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the view: the list, or the script it names, opened at a tab.
type route struct {
	script string
	tab    tab
}

// page is the view's state.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	scripts *core.Resource[[]Script]
	query   *core.Signal[string]

	// The dialog names the file that was picked.
	naming *core.Signal[bool]
	name   *core.Signal[string]
	file   *core.Signal[string]
	source []byte
}

func (v View) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	p := &page{View: v, cx: cx, client: client, nav: base.NewNav(cx, route{}), query: core.NewSignal(cx, ""), naming: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), file: core.NewSignal(cx, "")}
	p.scripts = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Script, error) {
		return client.List(ctx, v.AccountID)
	})
	return p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.script == "" {
			return p.list(cx)
		}
		return p.script(cx, r)
	})
}

// list is the page of all scripts.
func (p *page) list(cx *core.Scope) base.NavPage {
	add := func(id string) core.Node {
		return ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, OnPress: p.pick, TestID: id}
	}
	return kit.Page{Title: locales.Title(cx), TestID: "workers",
		Actions: []core.Node{kit.Refresh(cx, p.scripts.Loading, p.scripts.Refetch), add("add")},
		Body: core.Group{
			kit.Async[[]Script]{Resource: p.scripts, IsEmpty: func(l []Script) bool { return len(l) == 0 },
				Empty: kit.Blank{Icon: lucide.Zap, Title: locales.None(cx), TestID: "empty"}, Then: p.table},
			p.create(cx),
		}}.Screen(cx)
}

func (p *page) table(cx *core.Scope, get func() []Script) core.Node {
	shown := func() []Script {
		q := p.query.Get()
		return slices.DeleteFunc(slices.Clone(get()), func(s Script) bool { return !kit.Matches(q, append([]string{s.Name}, s.Handlers...)...) })
	}
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.query, locales.Search(cx))),
		kit.Table[Script]{TestID: "script", Label: locales.Title(cx), Rows: shown, Key: func(s Script) string { return s.Name }, OnOpen: func(s Script) { p.nav.Push(route{script: s.Name}) },
			Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[Script]{
				{Title: locales.Name(cx), Flex: 2, Text: func(s Script) string { return s.Name }},
				{Title: locales.Handlers(cx), Flex: 2, Text: func(s Script) string { return strings.Join(s.Handlers, ", ") }},
				{Title: locales.UsageModel(cx), Width: 100, Wide: true, Text: func(s Script) string { return p.usageModel(s.UsageModel) }},
				{Title: locales.Modified(cx), Width: 110, Trailing: true, End: true, Text: func(s Script) string { return kit.Ago(cx, s.Modified) }},
			}})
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
		}, func() {
			p.source = source
			p.file.Set(name)
			p.name.Set(scriptName(name))
			p.naming.Set(true)
		})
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

// create is the dialog that uploads the picked file.
func (p *page) create(cx *core.Scope) core.Node {
	return kit.Form{Open: p.naming, Title: locales.Add(cx), Action: locales.Create(cx), TestID: "create",
		Reload: p.scripts.Refetch,
		Valid:  func() bool { return strings.TrimSpace(p.name.Get()) != "" },
		Fields: []core.Node{
			kit.Field{Label: locales.Module(cx), Control: core.Text{ContentFunc: p.file.Get, MaxLines: 1, EllipsizeMode: core.EllipsizeMiddle, Style: ui.TypeCode}},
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
