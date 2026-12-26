package devices

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View is an account's devices with Cloudflare's client, and the profiles that set it up.
type View struct {
	Session   *session.Session
	AccountID string
	// Item opens the device with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

const (
	tabDevices  = "devices"
	tabProfiles = "profiles"
)

// typing is how long the search waits for another key before it asks Cloudflare.
const typing = 300 * time.Millisecond

// route is a page over the first one; the zero route is that one. key tells the pages apart.
type route struct {
	key int
	// device and profile are what the page shows, as the list had it.
	device  *Device
	profile *Profile
	// split and locals are what a page of a profile's lists shows, which the profile's own page under it has read.
	split  *core.Resource[Split]
	locals *core.Resource[[]Local]
}

type page struct {
	View
	cx     *core.Scope
	client *Client
	nav    *base.Nav[route]
	keys   int
	tab    *core.Signal[string]

	// search is what stands in the search field, which asked follows once the typing stops.
	search *core.Signal[string]
	asked  *core.Signal[string]
	access *core.Signal[Access]
	// devices are the pages loaded so far, as one.
	devices *core.Resource[Page]
	more    *kit.Task
	// wanted is whether the list asked for more, which it does once for as many rows, while that could not be had.
	wanted bool
	// lists counts the times the list began anew.
	lists int

	profiles *core.Resource[[]Profile]
	// task changes profiles where they are listed, one at a time.
	task    *kit.Task
	form    *profileForm
	confirm *kit.Confirm
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), tab: core.NewSignal(cx, tabDevices), search: core.NewSignal(cx, ""), asked: core.NewSignal(cx, ""), access: core.NewSignal(cx, Any), more: kit.NewTask(cx), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.devices = kit.NewResource(cx, v.Session, v.AccountID, func() (Query, bool) { return Query{Search: p.asked.Get(), Access: p.access.Get()}, true }, func(ctx context.Context, q Query, _ core.ResourceInfo) (Page, error) {
		return p.client.Devices(ctx, v.AccountID, q, "")
	})
	cx.Effect(func() {
		if p.devices.Loading() {
			p.lists++
			p.wanted = p.more.Stop() || p.wanted
			p.more.Reset()
		} else if p.wanted {
			p.wanted = false
			cx.Post(p.loadMore)
		}
	})
	wanted := core.NewSignal(cx, false)
	p.profiles = kit.NewResource(cx, v.Session, v.AccountID, func() (struct{}, bool) { return struct{}{}, wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Profile, error) {
		return p.client.Profiles(ctx, v.AccountID)
	})
	p.form = newProfileForm(p)
	cx.Effect(func() {
		if p.tab.Get() == tabProfiles {
			wanted.Set(true)
		}
	})
	stop := func() bool { return false }
	cx.Effect(func() {
		q := strings.TrimSpace(p.search.Get())
		stop()
		stop = cx.AfterFunc(typing, func() { p.asked.Set(q) })
	})
	at := kit.Arrive(cx, v.Item)
	// Looking for all there are would load what no tab asked for yet.
	at.Lists = nil
	// There can be more devices than the list loads at once.
	wantedDevice := core.NewResource(cx, func() (string, bool) { return at.Item, at.Item != "" }, func(ctx context.Context, id string, _ core.ResourceInfo) (Device, error) {
		return p.client.Device(ctx, v.AccountID, id)
	})
	kit.Follow(cx, at, p.nav, func() ([]route, bool, error) {
		d, _ := wantedDevice.Get()
		return []route{{device: &d}}, !wantedDevice.Loading(), wantedDevice.Err()
	}, func(r route) kit.Item {
		if r.device == nil {
			return kit.Item{}
		}
		return kit.Item{ID: r.device.ID, Name: deviceName(cx, *r.device)}
	}, p.push)
	return core.View{Style: ui.FillRest, Children: []core.Node{
		p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
			switch {
			case r.device != nil:
				return newDevicePage(p, cx, r.key, *r.device).screen(cx)
			case r.split != nil:
				return newSplitPage(p, cx, r).screen(cx)
			case r.locals != nil:
				return newLocalsPage(p, cx, r).screen(cx)
			case r.profile != nil:
				return newProfilePage(p, cx, r.key, *r.profile).screen(cx)
			}
			if v.Back != nil {
				kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
			}
			return p.screen(cx)
		}),
		p.confirm, p.form.render(cx),
	}}
}

func (p *page) push(r route) {
	p.keys++
	r.key = p.keys
	p.nav.Push(r)
}

// drop takes the page key off the stack and leaves the others, one that came to stand on it too.
func (p *page) drop(key int) { p.nav.Remove(func(r route) bool { return r.key == key }) }

func (p *page) screen(cx *core.Scope) base.NavPage {
	profiles := func() bool { return p.tab.Get() == tabProfiles }
	body := core.VStack(ui.FillRest,
		core.View{Style: core.Style{FlexShrink: core.NoShrink, Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
			ui.Tabs[string]{Variant: ui.TabsUnderline, Value: p.tab.Get, OnChange: p.tab.Set, Label: locales.Title(cx), TestID: "tabs", Options: []ui.Option[string]{{Value: tabDevices, Label: locales.Devices(cx), TestID: "tab-devices"}, {Value: tabProfiles, Label: locales.Profiles(cx), TestID: "tab-profiles"}}}}},
		core.Show{When: profiles, Then: p.profilesView, Else: p.devicesView})
	loading := func() bool {
		if profiles() {
			return p.profiles.Loading()
		}
		return p.devices.Loading()
	}
	refresh := func() {
		if core.Untracked(cx, profiles) {
			p.profiles.Refetch()
		} else {
			p.devices.Refetch()
		}
	}
	add := core.Show{When: profiles, Then: func(cx *core.Scope) core.Node {
		return kit.New(ui.Button{Text: locales.AddProfile(cx), Icon: lucide.Plus, TestID: "add", OnPress: p.addProfile})
	}}
	menu := core.Dynamic(func(cx *core.Scope) core.Node {
		if profiles() {
			return kit.DashboardMenu(cx, kit.DashProfiles.In(p.AccountID))
		}
		return kit.DashboardMenu(cx, kit.DashDevices.In(p.AccountID))
	})
	return kit.Page{Title: locales.Title(cx), TestID: "devices-page", Body: body, Actions: []core.Node{kit.Refresh(cx, loading, refresh), menu, add}}.Screen(cx)
}

// devicesView is the table of the devices, those seen last in front.
func (p *page) devicesView(cx *core.Scope) core.Node {
	choices := []ui.Option[Access]{{Value: Any, Label: locales.AnyAccess(cx), TestID: "access-any"}, {Value: Active, Label: locales.Active(cx), TestID: "access-active"}, {Value: Inactive, Label: locales.Inactive(cx), TestID: "access-none"}}
	empty := core.Dynamic(func(cx *core.Scope) core.Node {
		if p.asked.Get() != "" || p.access.Get() != Any {
			return noMatch(cx)
		}
		return kit.Blank{Icon: lucide.MonitorSmartphone, Title: locales.NoDevices(cx), TestID: "no-devices"}
	})
	return core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, p.search, locales.SearchDevices(cx)), ui.Select[Access]{Options: choices, Value: p.access.Get, OnChange: p.access.Set, Label: locales.Access(cx), Style: core.Style{Width: core.Pt(140), FlexShrink: core.NoShrink}, TestID: "access"}),
		kit.Async[Page]{Resource: p.devices, IsEmpty: func(l Page) bool { return len(l.Devices) == 0 }, Empty: empty,
			Then: func(cx *core.Scope, get func() Page) core.Node {
				return kit.Table[Device]{TestID: "device", Label: locales.Devices(cx), Rows: func() []Device { return get().Devices }, Key: func(d Device) string { return d.ID }, OnOpen: func(d Device) { p.push(route{device: &d}) }, OnLoadMore: p.loadMore,
					Columns: []kit.Column[Device]{
						{Title: locales.Name(cx), Flex: 3, Text: func(d Device) string { return deviceName(cx, d) }},
						{Title: locales.Owner(cx), Flex: 3, Text: func(d Device) string { return ownerText(cx, d.Email, d.User) }},
						{Title: locales.System(cx), Flex: 3, Wide: true, Text: func(d Device) string { return systemText(d.System, d.Version) }},
						{Title: locales.LastSeen(cx), Width: 120, Text: func(d Device) string { return seenText(cx, d.Seen) }},
						{Title: locales.Access(cx), Width: 96, Trailing: true, Text: func(d Device) string { return accessText(cx, d.Active > 0) }, Cell: func(cx *core.Scope, row func() Device) core.Node {
							return accessBadge(cx, func() bool { return row().Active > 0 })
						}},
					}}
			}},
		kit.Trouble(cx, p.more.Err, p.loadMore))
}

// loaded is what the list shows, read without following it, and whether that is what was asked for last.
func (p *page) loaded() (now Page, ok bool) {
	p.cx.Untrack(func() {
		now, ok = p.devices.Get()
		ok = ok && p.devices.State() == core.ResourceReady
	})
	return now, ok
}

// loadMore adds the devices after the last ones.
func (p *page) loadMore() {
	last, ok := p.loaded()
	if !ok {
		p.wanted = true
		return
	}
	if last.Cursor == "" || core.Untracked(p.cx, p.more.Busy) {
		return
	}
	q, list := Query{Search: p.asked.GetUntracked(), Access: p.access.GetUntracked()}, p.lists
	var next Page
	p.more.RunQuiet(func(ctx context.Context) (err error) {
		next, err = p.client.Devices(ctx, p.AccountID, q, last.Cursor)
		return err
	}, func() {
		// A refresh or another search has begun a new list meanwhile.
		now, ok := p.loaded()
		if !ok || p.lists != list {
			return
		}
		// One that was seen meanwhile has moved to the front, and one that was there comes again.
		had := map[string]bool{}
		for _, d := range now.Devices {
			had[d.ID] = true
		}
		fresh := slices.DeleteFunc(next.Devices, func(d Device) bool { return had[d.ID] })
		p.devices.Mutate(Page{Devices: slices.Concat(now.Devices, fresh), Cursor: next.Cursor})
	})
}

// changed shows d in the list as it is now, or takes it out when it is gone.
func (p *page) changed(d Device, gone bool) {
	now := core.Untracked(p.cx, func() Page { l, _ := p.devices.Get(); return l })
	i := slices.IndexFunc(now.Devices, func(o Device) bool { return o.ID == d.ID })
	if i < 0 {
		return
	}
	now.Devices = slices.Clone(now.Devices)
	if gone {
		now.Devices = slices.Delete(now.Devices, i, i+1)
	} else {
		now.Devices[i] = d
	}
	kit.Settle(p.cx, p.devices, now)
}

// inWords is err, or ErrChanged said in the app's language.
func (p *page) inWords() func(error) error {
	changed := locales.Changed(p.cx)
	return func(err error) error {
		if errors.Is(err, ErrChanged) {
			return errors.New(changed)
		}
		return err
	}
}

func noMatch(cx *core.Scope) core.Node {
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"}
}

func deviceName(cx *core.Scope, d Device) string { return cmp.Or(d.Name, locales.Unnamed(cx)) }

func ownerText(cx *core.Scope, email, name string) string {
	return cmp.Or(email, name, locales.NoOwner(cx))
}

func seenText(cx *core.Scope, t time.Time) string {
	if t.IsZero() {
		return locales.Never(cx)
	}
	return kit.Ago(cx, t)
}

// systemText is an operating system as its maker writes it, with its version.
func systemText(system, version string) string {
	name := system
	for _, known := range [][2]string{{"windows", "Windows"}, {"mac", "macOS"}, {"linux", "Linux"}, {"ios", "iOS"}, {"android", "Android"}, {"chromeos", "ChromeOS"}} {
		if system == known[0] {
			name = known[1]
		}
	}
	return strings.TrimSpace(name + " " + version)
}

func accessText(cx *core.Scope, active bool) string {
	if active {
		return locales.Active(cx)
	}
	return locales.Inactive(cx)
}

func accessBadge(cx *core.Scope, active func() bool) core.Node {
	// In a view of its own the badge stands in the middle of its row, which it does not by itself.
	return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TestID: "access-state", TextFunc: func() string { return accessText(cx, active()) }, VariantFunc: func() ui.BadgeVariant {
		if active() {
			return ui.BadgeSuccess
		}
		return ui.BadgeDanger
	}}}}
}

func complaint(text func() string, testID string) core.Node {
	return core.Text{ContentFunc: text, Role: core.RoleAlert, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorDanger}), TestID: testID}
}

// typed is text without the spaces around it, or was when nobody touched it.
func typed(text, was string) string {
	if text == was {
		return was
	}
	return strings.TrimSpace(text)
}
