package kit

import (
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit/locales"
)

// Command is what every page may offer under one shortcut.
type Command uint8

const (
	CommandRefresh Command = iota
	CommandFind
	CommandNew
	CommandBack
)

// Shortcut is the command's key, on Apple's systems when apple.
func (c Command) Shortcut(apple bool) string {
	switch c {
	case CommandRefresh:
		return "mod+r"
	case CommandFind:
		return "mod+f"
	case CommandNew:
		return "mod+n"
	}
	if apple {
		return "mod+["
	}
	return "alt+left"
}

// Commands lets an app's menu run what the views offer: the page in front answers, and nothing does while a dialog is over it. The shortcuts work without one, and leave their keys to a menu that has them.
type Commands struct {
	cx *core.Scope
	// changed counts the changes to the fields below, which are not signals since pages come and go while others render.
	changed *core.Signal[int]
	posted  bool
	last    int
	pages   []int
	offers  []*offer
	dialogs int
	console *Switcher
	// steady are what keeps a page from being read again by itself: Steady.
	steady []*steady
}

type steady struct {
	cx   *core.Scope
	held func() bool
}

// Switcher is what the console adds to the commands of its pages.
type Switcher struct {
	// Pick shows the service id.
	Pick func(id string)
	// Find opens the dialog that finds anything of the account.
	Find func()
	// Link is the app's link to the page that shows, nil where the app has none.
	Link func() string
	// ShowSidebar brings the sidebar back where it and the service show one at a time, and Covers reports whether it hides the service so.
	ShowSidebar func()
	Covers      func() bool
}

type offer struct {
	page    int
	command Command
	can     func() bool
	run     func()
}

// CommandsKey is provided by an app whose menu has the commands, and by Root where none does: the pages find their own Refresh by them.
var CommandsKey = core.NewKey[*Commands]("nsgo-cloudflare commands", nil)

// pageKey is the number of the page a view is in: later ones are over earlier ones.
var pageKey = core.NewKey("nsgo-cloudflare page", 0)

// NewCommands returns the commands of an app, whose scope is cx.
func NewCommands(cx *core.Scope) *Commands {
	return &Commands{cx: cx, changed: core.NewSignal(cx, 0)}
}

// touch tells the readers that a field changed, once the views that change it are done.
func (c *Commands) touch() {
	if c.posted {
		return
	}
	c.posted = true
	c.cx.Post(func() {
		c.posted = false
		c.changed.Set(c.changed.GetUntracked() + 1)
	})
}

func (c *Commands) front(command Command) *offer {
	if c.Covered() || len(c.pages) == 0 || c.console != nil && c.console.Covers() {
		return nil
	}
	page := slices.Max(c.pages)
	for _, o := range slices.Backward(c.offers) {
		if o.page == page && o.command == command && (o.can == nil || o.can()) {
			return o
		}
	}
	return nil
}

// Can reports whether the page in front offers command now.
func (c *Commands) Can(command Command) bool { return c.front(command) != nil }

// Run has the page in front carry out command, if it offers it.
func (c *Commands) Run(command Command) {
	if o := core.Untracked(c.cx, func() *offer { return c.front(command) }); o != nil {
		o.run()
	}
}

// Covered reports whether a dialog is over the page.
func (c *Commands) Covered() bool {
	c.changed.Get()
	return c.dialogs > 0
}

// Switcher is the console's while it shows and no dialog is over it, else nil.
func (c *Commands) Switcher() *Switcher {
	if c.Covered() {
		return nil
	}
	return c.console
}

// Lead is how a view of a console opens what another service has.
type Lead struct {
	// To shows an item of a service, the service's first page without one.
	To func(service, item string)
	// Has reports whether the console shows the service.
	Has func(service string) bool
}

// LeadKey is provided by a console.
var LeadKey = core.NewKey[*Lead]("nsgo-cloudflare lead", nil)

// ProvideSwitcher gives the app's commands those of a console, for as long as cx lives.
func ProvideSwitcher(cx *core.Scope, s *Switcher) {
	c := CommandsKey.Use(cx)
	if c == nil {
		return
	}
	c.console = s
	c.touch()
	cx.Cleanup(func() {
		if c.console == s {
			c.console = nil
			c.touch()
		}
	})
}

// openPage counts the page of cx among those that show, over the ones there are.
func openPage(cx *core.Scope) {
	c := CommandsKey.Use(cx)
	if c == nil {
		return
	}
	c.last++
	page := c.last
	pageKey.Provide(cx, page)
	c.pages = append(c.pages, page)
	c.touch()
	c.keepFresh(cx, page)
	cx.Cleanup(func() {
		c.pages = slices.DeleteFunc(c.pages, func(p int) bool { return p == page })
		c.touch()
	})
}

// Covers says that a dialog is over the page while shown holds. A Form, a Confirm and an Info say so themselves.
func Covers(cx *core.Scope, shown func() bool) {
	keepWords(cx, shown)
	c := CommandsKey.Use(cx)
	if c == nil {
		return
	}
	cx.Effect(func() {
		if !shown() {
			return
		}
		c.dialogs++
		c.touch()
		cx.Cleanup(func() {
			c.dialogs--
			c.touch()
		})
	})
}

// offered is a control of a page that a command reaches as well.
type offered struct {
	core.Node
	command Command
	title   func() string
	can     func() bool
	run     func()
}

// Render implements core.Node.
func (o offered) Render(cx *core.Scope) core.Node {
	if o.command == CommandNew && ReadOnlyKey.Use(cx) {
		return core.Group{}
	}
	run := func() {
		if o.can == nil || core.Untracked(cx, o.can) {
			o.run()
		}
	}
	key := o.command.Shortcut(core.Untracked(cx, cx.Env().AppleKeys))
	when := core.KeyAuto
	if o.command == CommandBack {
		// NSGo leaves the arrows with any modifier to a text field, but no field outside Apple's systems uses this one.
		when = core.KeyAlways
	}
	cx.OnKeyWith(key, core.KeyOptions{When: when, YieldsToMenu: true, Title: o.title}, run)
	if c := CommandsKey.Use(cx); c != nil {
		mine := &offer{page: pageKey.Use(cx), command: o.command, can: o.can, run: o.run}
		c.offers = append(c.offers, mine)
		c.touch()
		cx.Cleanup(func() {
			c.offers = slices.DeleteFunc(c.offers, func(o *offer) bool { return o == mine })
			c.touch()
		})
	}
	return o.Node
}

// New is the button that adds to what its page shows, which the shortcut for something new presses too. A page has one. It is not there where nothing may be changed.
func New(b ui.Button) core.Node {
	can := func() bool { return (b.Disabled == nil || !b.Disabled()) && (b.Busy == nil || !b.Busy()) }
	title := b.TextFunc
	if title == nil {
		title = func() string { return b.Text }
	}
	return offered{Node: b, command: CommandNew, title: title, can: can, run: b.OnPress}
}

// goBack offers back on a page, by run.
func goBack(cx *core.Scope, body core.Node, can func() bool, run func()) core.Node {
	return offered{Node: body, command: CommandBack, title: func() string { return locales.Back(cx) }, can: can, run: run}
}
