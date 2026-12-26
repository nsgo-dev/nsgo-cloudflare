package tunnels

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// The tabs of a tunnel's page.
const (
	tabHostnames  = "hostnames"
	tabPrivate    = "private"
	tabConnectors = "connectors"
	tabLog        = "log"
)

// detail is a tunnel's page.
type detail struct {
	*page
	cx         *core.Scope
	id         string
	remote     bool
	tunnel     *core.Resource[Tunnel]
	config     *core.Resource[Config]
	connectors *core.Resource[[]Connector]
	tab        *core.Signal[string]
	task       *kit.Task
	host       *hostForm
	removal    *hostRemoval
	private    *privateRoutes
	log        *connectorLog

	renaming, rotating, deleting, showing *core.Signal[bool]
	newName, typed                        *core.Signal[string]
	// also is the choice the rotate and delete dialogs offer: to end the connections too.
	also  *core.Signal[bool]
	shown *core.Signal[link]
}

// link is a connection with the connector that holds it.
type link struct {
	connector  Connector
	connection Connection
}

func newDetail(p *page, cx *core.Scope, t Tunnel) *detail {
	d := &detail{page: p, cx: cx, id: t.ID, remote: t.Remote, tab: core.NewSignal(cx, tabHostnames), task: kit.NewTask(cx),
		renaming: core.NewSignal(cx, false), rotating: core.NewSignal(cx, false), deleting: core.NewSignal(cx, false), showing: core.NewSignal(cx, false),
		newName: core.NewSignal(cx, ""), typed: core.NewSignal(cx, ""), also: core.NewSignal(cx, false), shown: core.NewSignalFunc(cx, link{}, nil)}
	if !t.Remote {
		d.tab.Set(tabConnectors)
	}
	d.tunnel = core.NewResourceWithValue(cx, t, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Tunnel, error) {
		return p.client.Get(ctx, p.AccountID, t.ID)
	})
	d.connectors = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Connector, error) {
		return p.client.Connectors(ctx, p.AccountID, t.ID)
	})
	d.config = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, t.Remote }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Config, error) {
		return p.client.Config(ctx, p.AccountID, t.ID)
	})
	d.host, d.removal, d.private, d.log = newHostForm(d), newHostRemoval(d), newPrivateRoutes(d), newConnectorLog(d)
	return d
}

func (d *detail) now() Tunnel {
	t, _ := d.tunnel.Get()
	return t
}

func (d *detail) name() string { return d.now().Name }

// reload loads what the page shows again.
func (d *detail) reload() {
	d.tunnel.Refetch()
	d.connectors.Refetch()
	if d.remote {
		d.config.Refetch()
	}
	if d.private.wanted.GetUntracked() {
		d.private.list.Refetch()
	}
}

// show opens a tab.
func (d *detail) show(tab string) {
	if tab == tabPrivate {
		d.private.wanted.Set(true)
	}
	d.tab.Set(tab)
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	loading := func() bool {
		return d.tunnel.Loading() || d.connectors.Loading() || d.config.Loading() || d.private.list.Loading()
	}
	add := core.Dynamic(func(cx *core.Scope) core.Node {
		switch {
		case d.tab.Get() == tabPrivate:
			return kit.New(ui.Button{Text: locales.AddRoute(cx), Icon: lucide.Plus, TestID: "add-route", OnPress: func() { d.private.edit(PrivateRoute{}) }})
		case d.remote:
			return kit.New(ui.Button{Text: locales.AddHostname(cx), Icon: lucide.Plus, TestID: "add-hostname", OnPress: func() { d.host.edit(Host{}) },
				Disabled: func() bool { _, ok := d.config.Get(); return !ok }})
		}
		return core.Group{}
	})
	actions := []core.Node{kit.Refresh(cx, loading, d.reload), d.menu(cx), add}
	body := core.VStack(ui.FillRest, d.summary(cx), d.tabs(cx),
		core.Dynamic(func(cx *core.Scope) core.Node {
			switch d.tab.Get() {
			case tabPrivate:
				return d.private.table(cx)
			case tabConnectors:
				return d.links(cx)
			case tabLog:
				return d.log.tab(cx)
			}
			return d.hostnames(cx)
		}),
		d.renameForm(cx), d.rotateForm(cx), d.deleteDialog(cx), d.linkInfo(cx), d.host, d.removal, d.private)
	return kit.Page{TitleFunc: d.name, Body: body, Back: func() { d.nav.Pop(1) }, TestID: "tunnel-page", Actions: actions}.Screen(cx)
}

// tabs scroll sideways where they do not fit, as on a phone.
func (d *detail) tabs(cx *core.Scope) core.Node {
	labels := map[string]*core.Ref{}
	option := func(tab, label string) ui.Option[string] {
		labels[tab] = &core.Ref{}
		return ui.Option[string]{Value: tab, Label: label, TestID: "tab-" + tab, Content: core.Text{Content: label, MaxLines: 1, Ref: labels[tab]}}
	}
	list := ui.Tabs[string]{Variant: ui.TabsUnderline, Value: d.tab.Get, OnChange: d.show, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{
		option(tabHostnames, locales.Hostnames(cx)), option(tabPrivate, locales.PrivateRoutes(cx)), option(tabConnectors, locales.Connectors(cx)), option(tabLog, locales.LiveLog(cx))}}
	cx.Effect(func() {
		labels[d.tab.Get()].Reveal(core.RevealOptions{Horizontal: core.ScrollAlignCenter, Animated: true})
	})
	return core.View{Style: core.Style{FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
		core.Scroll{Horizontal: true, HideIndicator: true, Children: []core.Node{list}}}}
}

// summary is the line under the title: how the tunnel does, since when it is there, and its ID.
func (d *detail) summary(cx *core.Scope) core.Node {
	muted := ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})
	return core.HStack(core.Style{Gap: 12, RowGap: 4, Wrap: core.Wrap, Padding: core.Symmetric(8, kit.Gutter)},
		badge(cx, func() Status { return d.now().Status }),
		core.Show{When: func() bool { _, ok := d.connectors.Get(); return ok }, Then: func(cx *core.Scope) core.Node {
			return core.Text{ContentFunc: func() string {
				list, _ := d.connectors.Get()
				return locales.ConnectorsCount(cx, len(list))
			}, Style: muted, TestID: "connector-count"}
		}},
		core.Text{ContentFunc: func() string { return locales.CreatedAgo(cx, kit.Ago(cx, d.now().Created)) }, Style: muted},
		core.HStack(core.Style{Gap: 2, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			core.Text{Content: d.id, MaxLines: 1, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
			kit.CopyButton(cx, locales.Id(cx), func() string { return d.id })),
	)
}

func (d *detail) menu(cx *core.Scope) core.Node {
	open := core.NewSignal(cx, false)
	return kit.More(open, locales.More(cx),
		ui.MenuItem{Text: locales.Install(cx), Icon: lucide.Terminal, TestID: "show-install", OnSelect: func() { d.install.show(d.id) }},
		ui.MenuItem{Text: locales.Rename(cx), Icon: lucide.Pencil, TestID: "rename", OnSelect: func() {
			d.newName.Set(core.Untracked(d.cx, d.name))
			d.renaming.Set(true)
		}},
		kit.InDashboard(cx, kit.DashTunnel.In(d.AccountID, d.id)),
		ui.MenuSeparator{},
		ui.MenuItem{Text: locales.Rotate(cx), Icon: lucide.KeyRound, TestID: "rotate", OnSelect: func() {
			d.also.Set(false)
			d.rotating.Set(true)
		}},
		ui.MenuItem{Text: locales.Disconnect(cx), Icon: lucide.Unplug, TestID: "disconnect", Disabled: func() bool { return !d.connected() }, OnSelect: func() {
			d.confirm.Ask(locales.DisconnectTitle(d.cx), locales.DisconnectText(d.cx, core.Untracked(d.cx, d.name)), locales.Disconnect(d.cx),
				func(ctx context.Context) error { return d.client.Disconnect(ctx, d.AccountID, d.id) }, func() {
					kit.Notify(d.cx, locales.Disconnected(d.cx))
					d.reload()
					d.page.reload()
				})
		}},
		ui.MenuItem{Text: locales.DeleteTunnel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			d.typed.Set("")
			d.also.Set(false)
			d.deleting.Set(true)
		}},
	)
}

// connected reports whether the tunnel has connectors now, as far as the page knows.
func (d *detail) connected() bool {
	if list, ok := d.connectors.Get(); ok {
		return len(list) > 0
	}
	return d.now().Status.Connected()
}

func (d *detail) renameForm(cx *core.Scope) core.Node {
	name := ""
	return kit.Form{Open: d.renaming, Title: locales.Rename(cx), TestID: "rename-form",
		Fields: []core.Node{kit.TextField(locales.Name(cx), d.newName, ui.Input{AutoFocus: true, TestID: "rename-name"})},
		Valid:  func() bool { n := strings.TrimSpace(d.newName.Get()); return n != "" && n != d.name() },
		Submit: func() func(ctx context.Context) error {
			name = strings.TrimSpace(d.newName.GetUntracked())
			return func(ctx context.Context) error { return d.client.Rename(ctx, d.AccountID, d.id, name) }
		},
		Done: func() {
			t := core.Untracked(d.cx, d.now)
			t.Name = name
			d.tunnel.Mutate(t)
			// A load on its way may have read the name from before.
			d.tunnel.Refetch()
			kit.Notify(d.cx, locales.Renamed(d.cx))
			d.page.reload()
		}}
}

func (d *detail) rotateForm(cx *core.Scope) core.Node {
	var stillConnected error
	return kit.Form{Open: d.rotating, Title: locales.Rotate(cx), Action: locales.Rotate(cx), TestID: "rotate-form",
		Fields: []core.Node{
			core.Text{Content: locales.RotateText(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})},
			ui.Checkbox{Text: locales.RotateNow(cx), Checked: d.also.Get, OnChange: d.also.Set, TestID: "rotate-now"},
		},
		Submit: func() func(ctx context.Context) error {
			also := d.also.GetUntracked()
			return func(ctx context.Context) error {
				stillConnected = nil
				if err := d.client.RotateToken(ctx, d.AccountID, d.id); err != nil {
					return err
				}
				if also {
					// The old token is gone by now: this is no reason to rotate again.
					stillConnected = d.client.Disconnect(ctx, d.AccountID, d.id)
				}
				return nil
			}
		},
		Done: func() {
			if stillConnected != nil {
				kit.Fail(d.cx, errors.New(locales.StillConnected(d.cx, kit.Explain(d.cx, stillConnected))))
			} else {
				kit.Notify(d.cx, locales.Rotated(d.cx))
			}
			d.reload()
			d.page.reload()
			d.install.show(d.id)
		}}
}

// deleteDialog asks for the tunnel's name, and offers to end the connections Cloudflare would refuse for.
func (d *detail) deleteDialog(cx *core.Scope) core.Node {
	task := kit.NewTask(cx)
	task.Follow(d.deleting)
	matches := func() bool { return strings.TrimSpace(d.typed.Get()) == strings.TrimSpace(d.name()) }
	run := func() {
		if !core.Untracked(cx, matches) {
			return
		}
		also := d.also.GetUntracked()
		task.RunQuiet(func(ctx context.Context) error {
			if also {
				if err := d.client.Disconnect(ctx, d.AccountID, d.id); err != nil {
					return err
				}
			}
			return d.client.Delete(ctx, d.AccountID, d.id)
		}, func() {
			d.deleting.Set(false)
			kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
			d.page.reload()
			d.nav.Pop(1)
		})
	}
	label := func() string { return locales.DeleteTyped(cx, d.name()) }
	kit.Covers(cx, d.deleting.Get)
	return ui.Dialog{Open: d.deleting.Get, OnOpenChange: func(open bool, _ base.Reason) { d.deleting.Set(open) }, Role: core.RoleAlertDialog, NoCloseOnBackdropPress: true, TestID: "delete-dialog",
		TitleFunc: func() string { return locales.DeleteTitle(cx, d.name()) }, Description: locales.DeleteText(cx),
		Children: []core.Node{
			core.VStack(core.Style{Gap: 6},
				core.Text{ContentFunc: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
				ui.Input{LabelFunc: label, Value: d.typed.Get, OnChange: d.typed.Set, OnSubmit: func(string) { run() }, SubmitBehavior: core.SubmitBehaviorSubmit, AutoFocus: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "delete-name"}),
			core.Show{When: d.connected, Then: func(cx *core.Scope) core.Node {
				return ui.Checkbox{Text: locales.DeleteFirst(cx), Checked: d.also.Get, OnChange: d.also.Set, TestID: "delete-first"}
			}},
			core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return kit.Explain(cx, task.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "delete-error"}
			}},
		},
		Footer: []core.Node{
			ui.Button{Text: kit.CancelLabel(cx), Variant: ui.ButtonSecondary, OnPress: func() { d.deleting.Set(false) }, TestID: "delete-cancel"},
			ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, Busy: task.Busy, Disabled: func() bool { return !matches() }, OnPress: run, TestID: "delete-action"},
		}}
}

// withConnectors shows what then builds while the tunnel has connectors.
func (d *detail) withConnectors(cx *core.Scope, then func(cx *core.Scope, get func() []Connector) core.Node) core.Node {
	return kit.Async[[]Connector]{Resource: d.connectors, IsEmpty: func(l []Connector) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Unplug, Title: locales.NoConnectors(cx), TestID: "no-connectors",
			Action: ui.Button{Text: locales.Install(cx), Variant: ui.ButtonSecondary, OnPress: func() { d.install.show(d.id) }, TestID: "install-first"}},
		Then: then}
}

// links is the table of the connectors' connections.
func (d *detail) links(cx *core.Scope) core.Node {
	return d.withConnectors(cx, func(cx *core.Scope, get func() []Connector) core.Node {
		rows := func() []link {
			var all []link
			for _, c := range get() {
				if len(c.Connections) == 0 {
					all = append(all, link{connector: c})
				}
				for _, n := range c.Connections {
					all = append(all, link{connector: c, connection: n})
				}
			}
			return all
		}
		return kit.Table[link]{TestID: "connection", Label: locales.Connectors(cx), Rows: rows, Key: func(l link) string { return l.connector.ID + l.connection.ID },
			OnOpen: func(l link) {
				d.shown.Set(l)
				d.showing.Set(true)
			},
			Name: func(l link) string { return l.connection.DataCenter + " " + l.connector.ID },
			Columns: []kit.Column[link]{
				{Title: locales.DataCenter(cx), Width: 88, Text: func(l link) string { return l.connection.DataCenter }},
				{Title: locales.Connector(cx), Flex: 2, Mono: true, Wide: true, Text: func(l link) string { return l.connector.ID }},
				{Title: locales.Version(cx), Width: 84, Text: func(l link) string { return l.connector.Version }},
				{Title: locales.Origin(cx), Flex: 1, Mono: true, Text: func(l link) string { return l.connection.OriginIP }},
				{Title: locales.Connected(cx), Width: 96, Trailing: true, Text: func(l link) string { return kit.Ago(cx, l.connection.Opened) }},
			}}
	})
}

func (d *detail) linkInfo(cx *core.Scope) core.Node {
	value := func(title string, get func(link) string) core.Node {
		return core.Show{When: func() bool { return get(d.shown.Get()) != "" }, Then: func(cx *core.Scope) core.Node {
			return kit.Value(cx, title, func() string { return get(d.shown.Get()) })
		}}
	}
	return kit.Info{Open: d.showing, Title: locales.Connection(cx), TestID: "connection-info", Children: []core.Node{ui.FormSection{Children: []core.Node{
		value(locales.Connector(cx), func(l link) string { return l.connector.ID }),
		value(locales.Version(cx), func(l link) string { return l.connector.Version }),
		value(locales.System(cx), func(l link) string { return l.connector.Arch }),
		value(locales.Started(cx), func(l link) string { return kit.Time(cx, l.connector.Started) }),
		value(locales.DataCenter(cx), func(l link) string { return l.connection.DataCenter }),
		value(locales.Origin(cx), func(l link) string { return l.connection.OriginIP }),
		value(locales.Connected(cx), func(l link) string { return kit.Time(cx, l.connection.Opened) }),
	}}}}
}

// rule is a row of the hostnames: one of the hosts, or the catch-all after them.
type rule struct {
	Host
	key  string
	last bool
}

func rulesOf(c Config) []rule {
	seen := map[string]int{}
	rows := make([]rule, 0, len(c.Hosts)+1)
	for _, h := range c.Hosts {
		key := h.Hostname + h.Path
		seen[key]++
		if n := seen[key]; n > 1 {
			key += "#" + strconv.Itoa(n)
		}
		rows = append(rows, rule{Host: h, key: key})
	}
	return append(rows, rule{Host: Host{Service: c.CatchAll}, key: "catch-all", last: true})
}

func (d *detail) hostnames(cx *core.Scope) core.Node {
	if !d.remote {
		return kit.Blank{Icon: lucide.FileCog, Title: locales.LocalConfig(cx), TestID: "local-config"}
	}
	open := func(r rule) {
		if r.last {
			d.host.editCatchAll(r.Service)
			return
		}
		d.host.edit(r.Host)
	}
	name := func(r rule) string {
		switch {
		case r.last:
			return locales.CatchAll(cx)
		case r.Hostname == "":
			return locales.AnyHostname(cx)
		}
		return r.Hostname
	}
	return kit.Async[Config]{Resource: d.config, IsEmpty: func(c Config) bool { return len(c.Hosts) == 0 && c.CatchAll == NotFound },
		Empty: kit.Blank{Icon: lucide.Globe, Title: locales.NoHostnames(cx), TestID: "no-hostnames"},
		Then: func(cx *core.Scope, get func() Config) core.Node {
			return kit.Table[rule]{TestID: "hostname", Label: locales.Hostnames(cx), Rows: func() []rule { return rulesOf(get()) }, Key: func(r rule) string { return r.key }, OnOpen: open,
				Name: func(r rule) string { return name(r) + r.Path },
				Acts: func(r rule) []kit.Act {
					if r.last {
						return nil
					}
					return kit.Acts(d.hostItems(cx, func() rule { return r }, get)...)
				},
				Columns: []kit.Column[rule]{
					{Title: locales.Hostname(cx), Flex: 1, Text: name, Cell: func(cx *core.Scope, row func() rule) core.Node {
						return core.HStack(core.Style{Gap: 8, MinWidth: core.Pt(0)},
							core.Text{ContentFunc: func() string { return name(row()) }, MaxLines: 1, Style: ui.TypeLabel.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
							core.Text{ContentFunc: func() string { return row().Path }, MaxLines: 1, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})})
					}},
					{Title: locales.Service(cx), Flex: 1, Mono: true, Text: func(r rule) string { return r.Service }},
					{Width: 28, Trailing: true, Cell: func(cx *core.Scope, row func() rule) core.Node {
						return d.hostMenu(cx, row, get, func() string { return name(row()) + row().Path })
					}},
				}}
		}}
}

// hostMenu is a hostname's menu; the catch-all has none, since it neither moves nor goes.
func (d *detail) hostMenu(cx *core.Scope, row func() rule, config func() Config, name func() string) core.Node {
	return core.Show{When: func() bool { return !row().last }, Then: func(cx *core.Scope) core.Node {
		return rowMenu(cx, "hostname-menu", name, d.hostItems(cx, row, config)...)
	}}
}

// rowMenu is the menu at the end of a table's row, which name calls.
func rowMenu(cx *core.Scope, id string, name func() string, items ...core.Node) core.Node {
	open := core.NewSignal(cx, false)
	label := func() string { return locales.MoreFor(cx, name()) }
	return ui.Menu{Open: open.Get, OnOpenChange: func(o bool, _ base.Reason) { open.Set(o) }, LabelFunc: label, TestID: id,
		Trigger: ui.Button{Icon: lucide.Ellipsis, LabelFunc: label, Variant: ui.ButtonGhost, Size: ui.SizeSmall}, Placement: core.PlaceBottom, Align: core.AlignEnd, Children: items}
}

// hostItems is what the menu of row does.
func (d *detail) hostItems(cx *core.Scope, row func() rule, config func() Config) []core.Node {
	index := func() int { return config().Index(row().Host) }
	host := func() Host { return core.Untracked(cx, row).Host }
	return []core.Node{
		ui.MenuItem{Text: locales.Edit(cx), Icon: lucide.Pencil, OnSelect: func() { d.host.edit(host()) }, TestID: "hostname-edit"},
		ui.MenuItem{Text: locales.MoveUp(cx), Icon: lucide.ArrowUp, Disabled: func() bool { return index() <= 0 || d.task.Busy() }, OnSelect: func() { d.move(host(), -1) }, TestID: "hostname-up"},
		ui.MenuItem{Text: locales.MoveDown(cx), Icon: lucide.ArrowDown, Disabled: func() bool { return index() >= len(config().Hosts)-1 || d.task.Busy() }, OnSelect: func() { d.move(host(), 1) }, TestID: "hostname-down"},
		ui.MenuSeparator{},
		ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, OnSelect: func() { d.removal.ask(host()) }, TestID: "hostname-delete"},
	}
}

// errGone is a change of a hostname that is no longer in the configuration as the page showed it.
var errGone = errors.New("the hostname is gone")

// configure returns the request that saves change, and puts what Cloudflare then keeps in saved.
func (d *detail) configure(change func(*Config) error, saved *Config) func(ctx context.Context) error {
	gone := locales.Changed(d.cx)
	return func(ctx context.Context) error {
		c, err := d.client.Configure(ctx, d.AccountID, d.id, change)
		if errors.Is(err, errGone) {
			return errors.New(gone)
		}
		*saved = c
		return err
	}
}

// move puts h by places down the order, up when negative.
func (d *detail) move(h Host, by int) {
	var saved Config
	d.task.Run(d.configure(func(c *Config) error {
		i := c.Index(h)
		if i < 0 || i+by < 0 || i+by >= len(c.Hosts) {
			return errGone
		}
		c.Hosts[i], c.Hosts[i+by] = c.Hosts[i+by], c.Hosts[i]
		return nil
	}, &saved), func() { kit.Settle(d.cx, d.config, saved) })
}
