package kit_test

import (
	"slices"
	"testing"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// commandPages is a stack of two pages that write down what ran on them.
type commandPages struct {
	ran      []string
	loading  *core.Signal[bool]
	info     *core.Signal[bool]
	query    *core.Signal[string]
	commands *kit.Commands
	menu     bool
}

func (p *commandPages) note(what string) func() { return func() { p.ran = append(p.ran, what) } }

func (p *commandPages) Render(cx *core.Scope) core.Node {
	p.loading, p.info, p.query = core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, "")
	if p.menu {
		p.commands = kit.NewCommands(cx)
		kit.CommandsKey.Provide(cx, p.commands)
	}
	nav := base.NewNav(cx, 1)
	return nav.Stack(ui.FillRest, func(cx *core.Scope, page int, _ func() int) base.NavPage {
		if page == 2 {
			return kit.Page{Title: "Second", Back: func() { p.note("back")(); nav.Pop(1) }, Body: core.Text{Content: "Under it"}, Actions: []core.Node{kit.Refresh(cx, nil, p.note("refresh 2"))}}.Screen(cx)
		}
		return kit.Page{Title: "First", Body: core.VStack(core.Style{},
			kit.Bar(kit.Search(cx, p.query, "")), ui.Button{Text: "Open", OnPress: func() { nav.Push(2) }},
			kit.Info{Open: p.info, Title: "About", TestID: "about"}),
			Actions: []core.Node{kit.Refresh(cx, p.loading.Get, p.note("refresh 1")), kit.New(ui.Button{Text: "Add", OnPress: p.note("new")})}}.Screen(cx)
	})
}

// do changes the app's signals.
func do(app *nsgotest.App, change func()) {
	app.Post(change)
	app.Settle()
}

func (p *commandPages) take() []string {
	ran := p.ran
	p.ran = nil
	return ran
}

// TestShortcuts runs the commands of the page in front by their keys, with an app's menu and without one, on each system's keys.
func TestShortcuts(t *testing.T) {
	for _, os := range []core.OS{core.OSMacOS, core.OSLinux} {
		for _, menu := range []bool{false, true} {
			p := &commandPages{menu: menu}
			app := nsgotest.Start(t, func(*core.Scope) core.Node { return p }, nsgotest.Size(800, 600), nsgotest.Environment(core.Environment{OS: os, Idiom: core.IdiomDesktop, Locale: "en-US"}))
			back := kit.CommandBack.Shortcut(os == core.OSMacOS)
			keys := func(what string, want ...string) {
				t.Helper()
				for _, k := range []string{"mod+r", "mod+n", back} {
					app.Key(k)
				}
				if got := p.take(); !slices.Equal(got, want) {
					t.Errorf("%v, menu %v: %s the keys ran %q, not %q", os, menu, what, got, want)
				}
			}
			keys("on the first page", "refresh 1", "new")
			app.Key("mod+f")
			if !app.Find("id:search").Focused {
				t.Errorf("%v: the filter has no focus", os)
			}
			do(app, func() { p.loading.Set(true) })
			keys("while it loads", "new")
			do(app, func() { p.loading.Set(false); p.info.Set(true) })
			keys("under a dialog")
			do(app, func() { p.info.Set(false) })
			app.Press("text:Open")
			keys("on the second page", "refresh 2", "back")
			keys("back on the first page", "refresh 1", "new")
		}
	}
}

// TestCommands offers an app's menu what the page in front can do now.
func TestCommands(t *testing.T) {
	p := &commandPages{menu: true}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return p }, nsgotest.Size(800, 600), nsgotest.Locale("en-US"))
	check := func(what string, want ...kit.Command) {
		t.Helper()
		app.Settle()
		var can []kit.Command
		do(app, func() {
			for _, c := range []kit.Command{kit.CommandRefresh, kit.CommandFind, kit.CommandNew, kit.CommandBack} {
				if p.commands.Can(c) {
					can = append(can, c)
				} else {
					p.commands.Run(c)
				}
			}
		})
		if !slices.Equal(can, want) || len(p.take()) > 0 {
			t.Errorf("%s it offers %v, not %v", what, can, want)
		}
	}
	check("on the first page", kit.CommandRefresh, kit.CommandFind, kit.CommandNew)
	do(app, func() { p.loading.Set(true) })
	check("while it loads", kit.CommandFind, kit.CommandNew)
	do(app, func() { p.info.Set(true) })
	check("under a dialog")
	do(app, func() { p.loading.Set(false); p.info.Set(false) })
	app.Press("text:Open")
	check("on the second page", kit.CommandRefresh, kit.CommandBack)
	do(app, func() { p.commands.Run(kit.CommandRefresh); p.commands.Run(kit.CommandBack) })
	if got := p.take(); !slices.Equal(got, []string{"refresh 2", "back"}) {
		t.Errorf("the menu ran %q", got)
	}
	app.Advance(1e9)
	check("back on the first page", kit.CommandRefresh, kit.CommandFind, kit.CommandNew)
}
