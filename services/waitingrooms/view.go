package waitingrooms

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/waitingrooms/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View shows a zone's waiting rooms, adds them, changes them and turns them on and off. It fills what holds it.
type View struct {
	Session *session.Session
	ZoneID  string
	// ZoneName is the host a new room starts with, and with AccountID the way to Cloudflare's dashboard: without a name there is none, and without an account the dashboard asks for it.
	ZoneName, AccountID string
	// Back, when set, puts a back button before the title, as in a page of a zone.
	Back func()
}

// page is the view's state.
type page struct {
	View
	cx      *core.Scope
	client  *Client
	rooms   *core.Resource[[]Room]
	task    *kit.Task
	confirm *kit.Confirm

	// The dialog edits a copy of editing, whose ID is empty for a new room.
	open                                               *core.Signal[bool]
	editing                                            *core.Signal[Room]
	name, note, host, path, active, perMinute, minutes *core.Signal[string]
	runs, all                                          *core.Signal[bool]
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		text := func() *core.Signal[string] { return core.NewSignal(cx, "") }
		p := &page{View: v, cx: cx, client: NewClient(v.Session), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx), open: core.NewSignal(cx, false), editing: core.NewSignal(cx, Room{}),
			name: text(), note: text(), host: text(), path: text(), active: text(), perMinute: text(), minutes: text(), runs: core.NewSignal(cx, false), all: core.NewSignal(cx, false)}
		p.rooms = kit.NewResource(cx, v.Session, v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Room, error) {
			return p.client.Rooms(ctx, v.ZoneID)
		})
		return kit.Single(cx, p.page(cx))
	})
}

func (p *page) page(cx *core.Scope) kit.Page {
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: func() {
		// It starts off, so that nobody waits before its page and numbers were looked at.
		p.edit(Room{Host: p.ZoneName, Path: "/", ActiveUsers: 1000, NewPerMinute: 500, Session: 5, Suspended: true})
	}})
	return kit.Page{Title: locales.Title(cx), TestID: "waitingrooms", Back: p.Back,
		Actions: []core.Node{kit.Refresh(cx, p.rooms.Loading, p.rooms.Refetch), kit.DashboardMenu(cx, kit.DashWaitingRooms.In(p.AccountID, p.ZoneName)), add},
		Body: core.Group{
			kit.Async[[]Room]{Resource: p.rooms, IsEmpty: func(l []Room) bool { return len(l) == 0 }, Empty: kit.Blank{Icon: lucide.Hourglass, Title: locales.NoRooms(cx), TestID: "empty"}, Then: p.table}, p.form(cx), p.confirm}}
}

func (p *page) table(cx *core.Scope, get func() []Room) core.Node {
	return kit.Table[Room]{TestID: "room", Label: locales.Title(cx), Rows: get, Key: func(r Room) string { return r.ID }, OnOpen: p.edit,
		Acts: func(r Room) []kit.Act {
			if p.task.Busy() {
				return nil
			}
			return []kit.Act{kit.Switching(cx, !r.Suspended, func(on bool) { p.turn(r, on) })}
		},
		Columns: []kit.Column[Room]{
			{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(func(r Room) string { return r.Name }), Text: func(r Room) string { return r.Name }},
			{Title: locales.Address(cx), Flex: 3, Mono: true, Compare: kit.ByText(func(r Room) string { return r.Host + r.Path }), Text: func(r Room) string { return r.Host + r.Path }},
			{Title: locales.Admits(cx), Flex: 2, Wide: true, Text: func(r Room) string {
				if r.QueueAll {
					return locales.NobodyNew(cx)
				}
				return locales.Limits(cx, r.ActiveUsers, r.NewPerMinute)
			}},
			{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(r Room) string { return kit.OnOff(cx, !r.Suspended) }, Cell: func(cx *core.Scope, row func() Room) core.Node {
				return ui.Switch{LabelFunc: func() string { return locales.EnableRoom(cx, row().Name) }, Disabled: p.task.Busy, Checked: func() bool { return !row().Suspended }, Size: ui.SizeSmall, TestID: "room-enabled",
					OnChange: func(on bool) { p.turn(core.Untracked(cx, row), on) }}
			}},
		}}
}

// turn has the room r queue visitors, or lets everybody through, and shows it at once.
func (p *page) turn(r Room, on bool) {
	if core.Untracked(p.cx, p.task.Busy) {
		return
	}
	list := slices.Clone(core.Untracked(p.cx, func() []Room { l, _ := p.rooms.Get(); return l }))
	if i := slices.IndexFunc(list, func(o Room) bool { return o.ID == r.ID }); i >= 0 {
		list[i].Suspended = !on
		p.rooms.Mutate(list)
	}
	p.task.Run(func(ctx context.Context) error {
		defer p.cx.Post(p.rooms.Refetch)
		_, err := p.client.Edit(ctx, p.ZoneID, r.ID, func(now *Room) error { now.Suspended = !on; return nil })
		return err
	}, nil)
}

// edit opens the dialog on r, a new room when it has no ID.
func (p *page) edit(r Room) {
	p.editing.Set(r)
	for field, text := range map[*core.Signal[string]]string{p.name: r.Name, p.note: r.Description, p.host: r.Host, p.path: r.Path, p.active: strconv.Itoa(r.ActiveUsers), p.perMinute: strconv.Itoa(r.NewPerMinute), p.minutes: strconv.Itoa(r.Session)} {
		field.Set(text)
	}
	p.runs.Set(!r.Suspended)
	p.all.Set(r.QueueAll)
	p.open.Set(true)
}

func goodName(name string) bool {
	return name != "" && !strings.ContainsFunc(name, func(c rune) bool {
		return c != '-' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
	})
}

func goodPath(path string) bool {
	return strings.HasPrefix(path, "/") && !strings.ContainsAny(path, "?#* ")
}

// goodHost reports whether the zone has host, as far as its name tells.
func (p *page) goodHost(host string) bool {
	return input.IsDomain(host) && (p.ZoneName == "" || host == p.ZoneName || strings.HasSuffix(host, "."+p.ZoneName))
}

// users is the number of visitors in a field.
func users(field *core.Signal[string]) (n int, ok bool) {
	n, ok = input.Number(field.Get())
	return n, ok && n >= Least && n <= most
}

// newOnes is how many visitors come in each minute, no more than there may be at once.
func (p *page) newOnes() (n int, ok bool) {
	n, ok = users(p.perMinute)
	if active, known := users(p.active); known && n > active {
		return n, false
	}
	return n, ok
}

func (p *page) stay() (n int, ok bool) {
	n, ok = input.Number(p.minutes.Get())
	return n, ok && n >= 1 && n <= 30
}

// read is the room the dialog holds; ok is false while something of it cannot be sent.
func (p *page) read(old Room) (r Room, ok bool) {
	r = old
	r.Name, r.Description, r.Host, r.Path = strings.TrimSpace(p.name.Get()), strings.TrimSpace(p.note.Get()), input.Host(p.host.Get()), strings.TrimSpace(p.path.Get())
	r.Suspended, r.QueueAll = !p.runs.Get(), p.all.Get()
	var active, perMinute, minutes bool
	r.ActiveUsers, active = users(p.active)
	r.NewPerMinute, perMinute = p.newOnes()
	r.Session, minutes = p.stay()
	return r, active && perMinute && minutes && goodName(r.Name) && goodPath(r.Path) && (r.Host == old.Host && old.ID != "" || p.goodHost(r.Host))
}

func (p *page) form(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := p.editing.Get()
		title := locales.AddRoom(cx)
		if old.ID != "" {
			title = locales.EditRoom(cx)
		}
		half := func(n core.Node) core.Node {
			return core.View{Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(150), MinWidth: core.Pt(0)}, Children: []core.Node{n}}
		}
		number := func(label, rule string, value *core.Signal[string], id string, read func() (int, bool)) core.Node {
			return kit.Field{Label: label, Rule: rule, Invalid: func() bool { _, ok := read(); return !ok }, Control: ui.Input{Label: label, Value: value.Get, OnChange: value.Set, KeyboardType: core.KeyboardNumber, TestID: id}}
		}
		plain := func(label, rule string, value *core.Signal[string], placeholder, id string, good func(string) bool) core.Node {
			return kit.Field{Label: label, Rule: rule, Invalid: func() bool { v := strings.TrimSpace(value.Get()); return v != "" && !good(v) },
				Control: ui.Input{Label: label, Value: value.Get, OnChange: value.Set, Placeholder: placeholder, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: id}}
		}
		toggle := func(title, detail string, value *core.Signal[bool], id string) core.Node {
			return ui.FormRow{Title: title, Detail: detail, Control: ui.Switch{Label: title, Checked: value.Get, OnChange: value.Set, TestID: id}}
		}
		f := kit.Form{Open: p.open, Title: title, TestID: "room-form", Reload: p.rooms.Refetch, Valid: func() bool { next, ok := p.read(old); return ok && (old.ID == "" || next != old) },
			Unsaved: func() bool { next, _ := p.read(old); return next != old },
			Submit:  func() func(ctx context.Context) error { return p.submit(old) },
			Done: func() {
				kit.Notify(p.cx, locales.Saved(p.cx))
				p.rooms.Refetch()
			},
			Fields: []core.Node{
				ui.FormSection{Children: []core.Node{toggle(locales.Enabled(cx), "", p.runs, "room-runs"), toggle(locales.QueueAll(cx), locales.QueueAllText(cx), p.all, "room-all")}},
				plain(locales.Name(cx), locales.NameRule(cx), p.name, "spring_sale", "room-name", goodName),
				plain(locales.Host(cx), locales.HostRule(cx), p.host, "shop.example.com", "room-host", func(h string) bool { h = input.Host(h); return h == old.Host || p.goodHost(h) }),
				plain(locales.Path(cx), locales.PathRule(cx), p.path, "/", "room-path", goodPath),
				core.View{Style: core.Style{Direction: core.Row, Wrap: core.Wrap, Gap: 12, AlignItems: core.AlignStart}, Children: []core.Node{
					half(number(locales.ActiveUsers(cx), locales.ActiveRule(cx, Least), p.active, "room-active", func() (int, bool) { return users(p.active) })),
					half(number(locales.NewPerMinute(cx), locales.NewRule(cx, Least), p.perMinute, "room-new", p.newOnes))}},
				number(locales.Stay(cx), locales.StayRule(cx), p.minutes, "room-session", p.stay),
				kit.TextField(locales.Note(cx), p.note, ui.Input{TestID: "room-note"}),
			}}
		if old.ID != "" {
			f.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "room-delete", OnPress: func() {
				p.open.Set(false)
				p.confirm.Ask(locales.DeleteTitle(p.cx, old.Name), locales.DeleteText(p.cx), kit.DeleteLabel(p.cx),
					func(ctx context.Context) error { return p.client.Delete(ctx, p.ZoneID, old.ID) },
					func() {
						kit.Notify(p.cx, locales.Deleted(p.cx))
						p.rooms.Refetch()
					})
			}}
		}
		return f
	})
}

// submit reads the dialog into the request that saves it.
func (p *page) submit(old Room) func(ctx context.Context) error {
	next := core.Untracked(p.cx, func() Room { r, _ := p.read(old); return r })
	changed := errors.New(locales.Changed(p.cx))
	return func(ctx context.Context) error {
		if old.ID == "" {
			_, err := p.client.Create(ctx, p.ZoneID, next)
			return err
		}
		_, err := p.client.Edit(ctx, p.ZoneID, old.ID, func(now *Room) error {
			if !now.same(old) {
				return changed
			}
			*now = next
			return nil
		})
		return err
	}
}

// same reports whether r and o are set alike, whenever that was.
func (r Room) same(o Room) bool {
	r.Modified = o.Modified
	return r == o
}
