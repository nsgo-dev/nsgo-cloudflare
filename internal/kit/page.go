package kit

import (
	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Gutter is the room between a page's edges and its content, as wide as ui.NavPage's own so that both start on one line.
const Gutter core.Points = 12

// Leave is how a service's first page goes back to what shows it, as to the console's sidebar in a narrow window.
type Leave struct {
	// When reports whether there is anywhere to go now; nil means always.
	When func() bool
	Go   func()
}

// LeaveKey is provided by what shows a service view beside its own navigation.
var LeaveKey = core.NewKey[*Leave]("nsgo-cloudflare leave", nil)

// outermost is the Leave of what holds the services itself, whatever Leave a view inside one provides.
var outermost = core.NewKey[*Leave]("nsgo-cloudflare outermost leave", nil)

// ProvideLeave is LeaveKey.Provide for what no stack of pages holds, such as the console: the system's back and Escape on a service's first page leave too, where a stack would go back by itself.
func ProvideLeave(cx *core.Scope, l *Leave) {
	LeaveKey.Provide(cx, l)
	outermost.Provide(cx, l)
}

// Page is a page of a service's stack: a title and actions over Body, which fills the rest and scrolls on its own.
type Page struct {
	Title     string
	TitleFunc func() string
	// Actions end the title's bar: icon buttons, the page's main button last.
	Actions []core.Node
	Body    core.Node
	// Back pops the page; nil for a stack's first page.
	Back func()
	// Unsaved reports whether leaving now loses something, which Back then asks about: the system's ways back run Back while it holds, and a console asks before it shows something else.
	Unsaved func() bool
	TestID  string
}

// Screen makes p a page of a base.Nav, called from the function given to Stack.
func (p Page) Screen(cx *core.Scope) base.NavPage {
	openPage(cx)
	leave := LeaveKey.Use(cx)
	body := core.Node(below{p.Body})
	if p.Back != nil {
		body = goBack(cx, body, nil, p.Back)
	} else if leave != nil {
		body = goBack(cx, body, leave.When, leave.Go)
	}
	page := base.NavPage{Title: p.Title, TitleFunc: p.TitleFunc, TestID: p.TestID, Children: []core.Node{body}}
	if p.Unsaved != nil {
		page.NoPopOnBackFunc, page.NoPopOnSwipeFunc = p.Unsaved, p.Unsaved
		page.OnBackPress = func() {
			if core.Untracked(cx, p.Unsaved) {
				p.Back()
			}
		}
		Hold(cx, p.Unsaved)
		keepWords(cx, p.Unsaved)
	}
	header := ui.NavHeader{OnBack: p.Back, BackLabel: locales.Back(cx), Trailing: p.Actions}
	if outer := outermost.Use(cx); outer != nil && p.Back == nil && leave == outer {
		takes := func() bool { return outer.When == nil || outer.When() }
		cx.OnBackPressWith(func() bool {
			if !takes() {
				return false
			}
			outer.Go()
			return true
		}, core.BackOptions{Takes: takes})
	}
	if p.Back != nil || leave == nil {
		return ui.NavPage(cx, page, header)
	}
	// Not the header's OnBack: the system's bars of iOS and Android draw their own back button, and only for a page of their stack.
	button := func(cx *core.Scope) core.Node { return BackButton(cx, leave.Go, "leave") }
	if leave.When == nil {
		header.Leading = []core.Node{button(cx)}
	} else {
		header.Leading = []core.Node{core.Show{When: leave.When, Then: button}}
	}
	return ui.NavPage(cx, page, header)
}

// BackButton leads out of what is no page of a stack. Its size is that of the headers' own, so that titles start on one line.
func BackButton(cx *core.Scope, back func(), id string) core.Node {
	return ui.IconButton{Icon: backIcon, Label: locales.Back(cx), Size: 32, OnPress: back, TestID: id}
}

// below lays body out under the page's bar. The system's on a phone lies over the page, and only a scroll view makes room for it by itself.
type below struct{ body core.Node }

// Render implements core.Node.
func (b below) Render(cx *core.Scope) core.Node {
	return core.View{Style: ui.FillRest, StyleFunc: func() core.Style {
		return core.Style{Padding: core.Edges{Top: ui.NavInset(cx)}}
	}, Children: []core.Node{b.body}}
}

// Scroll is a page's body of sections in one column, scrolling against the page's edges with the padding on its content. A finger that pulls it down loads the page's data again.
func Scroll(children ...core.Node) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		refresh, refreshing := pull(cx)
		return core.Scroll{Style: ui.FillRest, OnRefresh: refresh, Refreshing: refreshing, Children: []core.Node{
			core.VStack(core.Style{Padding: core.All(Gutter), Gap: 20, MaxWidth: core.Pt(880), Width: core.Pct(100)}, children...),
		}}
	})
}

// Refresh is the action that loads a page's data again.
func Refresh(cx *core.Scope, loading func() bool, refetch func()) core.Node {
	label := locales.Refresh(cx)
	return offered{Node: ui.IconButton{Icon: refreshIcon, Label: label, Shortcut: CommandRefresh.Shortcut(false), Disabled: loading, OnPress: refetch, TestID: "refresh"},
		command: CommandRefresh, title: func() string { return label }, can: func() bool { return loading == nil || !loading() }, run: refetch}
}

// Single is a service of one page, as a stack of its own, so it has the platform's header. p.Back leads out of the service.
func Single(cx *core.Scope, p Page) core.Node {
	nav := base.NewNav(cx, struct{}{})
	leave := p.Back
	p.Back = nil
	return nav.Stack(ui.FillRest, func(cx *core.Scope, _ struct{}, _ func() int) base.NavPage {
		if leave != nil {
			LeaveKey.Provide(cx, &Leave{Go: leave})
		}
		return p.Screen(cx)
	})
}

// Embed is a page of a stack that holds another service's view, which draws its own header.
func Embed(view core.Node) base.NavPage {
	return base.NavPage{HeaderHidden: true, Style: core.Style{Background: core.ColorBackground}, Children: []core.Node{view}}
}
