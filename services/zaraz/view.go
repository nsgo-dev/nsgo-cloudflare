package zaraz

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zaraz/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows the tools that Zaraz loads on a website, and switches them. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName names the exported file.
	ZoneName string
	// AccountID is the zone's account, for the links to the dashboard.
	AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// place is a page of the view.
type place int

const (
	placeTools place = iota
	placeHistory
)

// state is what the first page shows.
type state struct {
	Config
	previews bool
}

// past is the versions that were asked for, with more if there are older ones.
type past struct {
	versions []Version
	more     bool
}

// page is the view's state.
type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[place]
	state  *core.Resource[state]
	// switching turns a tool on or off, and exporting gets the file to save.
	switching *kit.Task
	confirm   *kit.Confirm
	exporting *core.Signal[bool]
	// publishing opens the form that asks for note.
	publishing *core.Signal[bool]
	note       *core.Signal[string]
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, placeTools), switching: kit.NewTask(cx), confirm: kit.NewConfirm(cx), exporting: core.NewSignal(cx, false), publishing: core.NewSignal(cx, false), note: core.NewSignal(cx, "")}
	p.state = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (s state, err error) {
		if s.Config, err = p.client.Config(ctx, v.ZoneID); err != nil {
			return s, err
		}
		s.previews, err = p.client.Previews(ctx, v.ZoneID)
		return s, err
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, at place, _ func() int) base.NavPage {
			if at == placeHistory {
				return p.history(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.tools(cx)
		}),
		p.publishForm(cx), p.exportForm(cx), p.confirm,
	}}
}

func (p *page) previews() bool {
	s, ok := p.state.Get()
	return ok && s.previews
}

// locked reports that a tool cannot be switched here, for a change would lose the value of a secret.
func (p *page) locked() bool {
	s, _ := p.state.Get()
	return s.Secret()
}

func (p *page) tools(cx *core.Scope) base.NavPage {
	actions := []core.Node{kit.Refresh(cx, p.state.Loading, p.state.Refetch),
		kit.MoreWhile(locales.More(cx),
			kit.Choice{When: p.previews, Item: ui.MenuItem{Text: locales.History(cx), Icon: lucide.RotateCcwClock, TestID: "history", OnSelect: func() { p.nav.Push(placeHistory) }}},
			kit.Choice{When: func() bool { s, _ := p.state.Get(); return len(s.Tools) > 0 }, Item: ui.MenuItem{Text: locales.Export(cx), Icon: lucide.Download, TestID: "export", OnSelect: func() { p.exporting.Set(true) }}},
			kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashZaraz.In(p.AccountID))})}
	if !kit.ReadOnlyKey.Use(cx) {
		actions = append(actions, core.Show{When: p.previews, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.Publish(cx), Icon: lucide.Rocket, TestID: "publish", OnPress: func() {
				p.note.Set("")
				p.publishing.Set(true)
			}}
		}})
	}
	return kit.Page{Title: "Zaraz", TestID: "zaraz", Actions: actions, Body: kit.Async[state]{Resource: p.state,
		IsEmpty: func(s state) bool { return len(s.Tools)+len(s.Triggers)+len(s.Variables) == 0 },
		Empty:   kit.Blank{Icon: lucide.Blocks, Title: locales.NoTools(cx), Action: kit.DashboardButton(cx, kit.DashZaraz.In(p.AccountID)), TestID: "empty"},
		Then:    p.sections}}.Screen(cx)
}

func (p *page) sections(cx *core.Scope, get func() state) core.Node {
	tool := func(cx *core.Scope, item func() Tool, _ func() int) core.Node {
		return ui.FormRow{TitleFunc: func() string { return item().Name }, TestID: "tool-row", DetailFunc: func() string {
			parts := []string{item().Component, locales.Actions(cx, item().Actions)}
			return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
		}, Control: ui.Switch{LabelFunc: func() string { return item().Name }, Checked: func() bool { return item().Enabled }, Disabled: func() bool { return p.locked() || p.switching.Busy() }, TestID: "tool", OnChange: func(on bool) { p.turn(core.Untracked(cx, item), on) }}}
	}
	variable := func(cx *core.Scope, item func() Variable, _ func() int) core.Node {
		return ui.FormRow{TitleFunc: func() string { return item().Name }, TestID: "variable", DetailFunc: func() string {
			switch v := item(); v.Type {
			case VariableSecret:
				return locales.Secret(cx)
			case VariableWorker:
				return locales.Worker(cx, v.Value)
			default:
				return v.Value
			}
		}}
	}
	return kit.Scroll(
		ui.FormSection{Title: locales.Tools(cx), TestID: "tools", FooterFunc: func() string {
			switch {
			case p.locked():
				return locales.Secrets(cx)
			case p.previews():
				return locales.Waits(cx)
			}
			return ""
		}, Children: []core.Node{
			core.Each(func() []Tool { return get().Tools }, func(t Tool) string { return t.ID }, tool),
			core.Show{When: func() bool { return len(get().Tools) == 0 }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.NoTools(cx)}
			}},
		}},
		core.Show{When: func() bool { return len(get().Triggers) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.Triggers(cx), TestID: "triggers", Children: []core.Node{core.Each(func() []Trigger { return get().Triggers }, func(t Trigger) string { return t.ID }, func(_ *core.Scope, item func() Trigger, _ func() int) core.Node {
				return ui.FormRow{TitleFunc: func() string { return item().Name }, DetailFunc: func() string { return item().Description }, TestID: "trigger"}
			})}}
		}},
		core.Show{When: func() bool { return len(get().Variables) > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.FormSection{Title: locales.Variables(cx), TestID: "variables", Children: []core.Node{core.Each(func() []Variable { return get().Variables }, func(v Variable) string { return v.ID }, variable)}}
		}},
	)
}

func (p *page) turn(t Tool, on bool) {
	var now Config
	secrets, gone := errors.New(locales.Secrets(p.cx)), errors.New(locales.NoTool(p.cx))
	p.switching.Run(func(ctx context.Context) (err error) {
		now, err = p.client.SwitchTool(ctx, p.ZoneID, t.ID, on)
		switch {
		case errors.Is(err, ErrSecrets):
			return secrets
		case errors.Is(err, ErrNoTool):
			return gone
		}
		return err
	}, func() {
		s, _ := p.state.Get()
		kit.Settle(p.cx, p.state, state{now, s.previews})
	})
}

// publishForm gives visitors the changes, with a word on what they are.
func (p *page) publishForm(cx *core.Scope) core.Node {
	return kit.Form{Open: p.publishing, Title: locales.PublishTitle(cx), Action: locales.Publish(cx), TestID: "publish-form",
		Fields: []core.Node{kit.TextField(locales.Note(cx), p.note, ui.Input{AutoFocus: true, TestID: "publish-note"})},
		Submit: func() func(ctx context.Context) error {
			note := strings.TrimSpace(p.note.Get())
			return func(ctx context.Context) error { return p.client.Publish(ctx, p.ZoneID, note) }
		},
		Done: func() {
			kit.Notify(p.cx, locales.Published(p.cx))
			p.state.Refetch()
		}}
}

// exportForm says what is in the file before it saves it.
func (p *page) exportForm(cx *core.Scope) core.Node {
	var data []byte
	return kit.Form{Open: p.exporting, Title: locales.ExportTitle(cx), Action: locales.Export(cx), Reads: true, TestID: "export-form",
		Fields: []core.Node{core.Text{Content: locales.ExportText(cx), Style: ui.TypeBody}},
		Submit: func() func(ctx context.Context) error {
			return func(ctx context.Context) (err error) {
				data, err = p.client.Export(ctx, p.ZoneID)
				return err
			}
		},
		Done: func() {
			file := core.SaveOptions{Name: kit.FileName("zaraz-"+p.ZoneName, "zaraz") + ".json", MIME: "application/json", Data: data}
			data = nil
			p.cx.SaveFile(file, func(_ bool, _ string, err error) { kit.Fail(p.cx, err) })
		}}
}

func (p *page) history(cx *core.Scope) base.NavPage {
	pages := core.NewSignal(cx, 1)
	loaded := kit.NewResource(cx, p.Session, p.ZoneID, func() (int, bool) { return pages.Get(), true }, func(ctx context.Context, pages int, _ core.ResourceInfo) (all past, err error) {
		for range pages {
			// Those published meanwhile move the rest on, so that a page may begin with what the last one ended with.
			next, err := p.client.History(ctx, p.ZoneID, len(all.versions))
			if err != nil {
				return past{}, err
			}
			for _, v := range next {
				if !slices.ContainsFunc(all.versions, func(o Version) bool { return o.ID == v.ID }) {
					all.versions = append(all.versions, v)
				}
			}
			if all.more = len(next) == HistoryPage; !all.more {
				break
			}
		}
		return all, nil
	})
	version := func(cx *core.Scope, item func() Version, _ func() int) core.Node {
		when := func() string { return kit.Time(cx, item().Created) }
		return ui.FormRow{TitleFunc: func() string {
			if text := item().Description; text != "" {
				return text
			}
			return locales.NoNote(cx)
		}, DetailFunc: when, TestID: "version", Control: ui.Button{Text: locales.Restore(cx), LabelFunc: func() string { return locales.RestoreNamed(cx, when()) }, Variant: ui.ButtonSecondary, Size: ui.SizeSmall, TestID: "restore", OnPress: func() {
			v := core.Untracked(cx, item)
			p.confirm.Ask(locales.RestoreTitle(p.cx, kit.Time(p.cx, v.Created)), locales.RestoreText(p.cx), locales.Restore(p.cx), func(ctx context.Context) error { return p.client.Restore(ctx, p.ZoneID, v.ID) }, func() {
				kit.Notify(p.cx, locales.Restored(p.cx))
				p.state.Refetch()
				p.nav.Remove(func(at place) bool { return at == placeHistory })
			})
		}}}
	}
	return kit.Page{Title: locales.History(cx), TestID: "zaraz-history", Back: func() { p.nav.Pop(1) }, Actions: []core.Node{kit.Refresh(cx, loaded.Loading, loaded.Refetch), kit.DashboardMenu(cx, kit.DashZarazHistory.In(p.AccountID))},
		Body: kit.Async[past]{Resource: loaded, IsEmpty: func(h past) bool { return len(h.versions) == 0 }, Empty: kit.Blank{Icon: lucide.RotateCcwClock, Title: locales.NoHistory(cx), TestID: "empty"}, Then: func(cx *core.Scope, get func() past) core.Node {
			return kit.Scroll(ui.FormSection{TestID: "versions", Children: []core.Node{
				core.Each(func() []Version { return get().versions }, func(v Version) int64 { return v.ID }, version),
				core.Show{When: func() bool { return get().more }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.Older(cx), Variant: ui.FormRowAccent, Disabled: loaded.Loading, TestID: "older", OnPress: func() { pages.Set(pages.GetUntracked() + 1) }}
				}},
			}})
		}}}.Screen(cx)
}
