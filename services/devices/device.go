package devices

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/devices/locales"
)

// devicePage is a device's page: what it is, who uses it, and its registrations.
type devicePage struct {
	*page
	cx            *core.Scope
	key           int
	id            string
	device        *core.Resource[Device]
	registrations *core.Resource[[]Registration]
	// restoring gives access back, which needs no question.
	restoring *kit.Task
	confirm   *kit.Confirm
}

func newDevicePage(p *page, cx *core.Scope, key int, d Device) *devicePage {
	return &devicePage{page: p, cx: cx, key: key, id: d.ID, restoring: kit.NewTask(cx), confirm: kit.NewConfirm(cx),
		device: core.NewResourceWithValue(cx, d, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Device, error) {
			return p.client.Device(ctx, p.AccountID, d.ID)
		}),
		registrations: core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Registration, error) {
			return p.client.Registrations(ctx, p.AccountID, d.ID)
		})}
}

func (d *devicePage) now() Device {
	v, _ := d.device.Get()
	return v
}

func (d *devicePage) reload() {
	d.device.Refetch()
	d.registrations.Refetch()
}

func (d *devicePage) screen(cx *core.Scope) base.NavPage {
	open := core.NewSignal(cx, false)
	actions := []core.Node{
		kit.Refresh(cx, func() bool { return d.device.Loading() || d.registrations.Loading() }, d.reload),
		kit.More(open, locales.MoreFor(cx, core.Untracked(cx, func() string { return deviceName(cx, d.now()) })), kit.InDashboard(cx, kit.DashDevices.In(d.AccountID)),
			ui.MenuItem{Text: locales.DeleteDevice(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: d.remove}),
		core.Show{When: func() bool { return d.now().Active > 0 }, Then: func(cx *core.Scope) core.Node {
			return ui.Button{Text: locales.Revoke(cx), Variant: ui.ButtonDanger, TestID: "revoke", OnPress: d.revoke}
		}},
	}
	body := kit.Async[Device]{Resource: d.device, Then: func(cx *core.Scope, _ func() Device) core.Node { return d.sections(cx) }}
	return kit.Page{TitleFunc: func() string { return deviceName(cx, d.now()) }, Body: core.Group{body, d.confirm}, Back: func() { d.drop(d.key) }, TestID: "device-page", Actions: actions}.Screen(cx)
}

func (d *devicePage) sections(cx *core.Scope) core.Node {
	facts := core.Dynamic(func(cx *core.Scope) core.Node {
		v := d.now()
		rows := []core.Node{
			ui.FormRow{Title: locales.Access(cx), Control: accessBadge(cx, func() bool { return v.Active > 0 })},
			ui.FormRow{Title: locales.Owner(cx), Value: func() string { return ownerText(cx, v.Email, v.User) }, TestID: "owner"},
			ui.FormRow{Title: locales.LastSeen(cx), Value: func() string { return seenText(cx, v.Seen) }},
			ui.FormRow{Title: locales.Enrolled(cx), Value: func() string { return kit.Time(cx, v.Created) }},
		}
		if v.Profile != "" {
			rows = append(rows, ui.FormRow{Title: locales.Profile(cx), Value: func() string { return v.Profile }})
		}
		var about []core.Node
		for _, one := range [][2]string{{locales.System(cx), systemText(v.System, v.Version)}, {locales.Client(cx), v.Client}, {locales.Model(cx), maker(v)}} {
			if one[1] != "" {
				about = append(about, ui.FormRow{Title: one[0], Value: func() string { return one[1] }})
			}
		}
		if v.Serial != "" {
			about = append(about, kit.Value(cx, locales.Serial(cx), func() string { return v.Serial }))
		}
		about = append(about, kit.Value(cx, "ID", func() string { return v.ID }))
		return core.VStack(core.Style{Gap: 20}, ui.FormSection{Children: rows, TestID: "access-section"}, ui.FormSection{Children: about, TestID: "about"})
	})
	registrations := kit.Async[[]Registration]{Resource: d.registrations, Style: core.Style{MinHeight: core.Pt(80)}, Then: func(cx *core.Scope, get func() []Registration) core.Node {
		return core.Dynamic(func(cx *core.Scope) core.Node {
			var rows []core.Node
			for _, r := range get() {
				state := func() string {
					if !r.Revoked.IsZero() {
						return locales.RevokedAt(cx, kit.Ago(cx, r.Revoked))
					}
					return locales.SeenAt(cx, seenText(cx, r.Seen))
				}
				who := ownerText(cx, r.Email, r.User)
				var control core.Node
				if !r.Revoked.IsZero() {
					control = ui.Button{Text: locales.Restore(cx), Label: locales.RestoreFor(cx, who), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, Disabled: d.restoring.Busy, TestID: "restore", OnPress: func() { d.restore(r.ID) }}
				}
				rows = append(rows, ui.FormRow{Title: who, Detail: strings.Join(slices.DeleteFunc([]string{r.IPv4, r.IPv6}, func(s string) bool { return s == "" }), "\n"), DetailStyle: core.Style{FontFamily: ui.Mono},
					// Under the addresses, which take a phone's width beside the button.
					Below: core.Text{ContentFunc: state, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}, Control: control, TestID: "registration"})
			}
			if len(rows) == 0 {
				rows = append(rows, ui.FormRow{Title: locales.NoRegistrations(cx), TitleStyle: core.Style{Color: core.ColorTextMuted}, TestID: "no-registrations"})
			}
			return ui.FormSection{Title: locales.Registrations(cx), Children: rows, TestID: "registrations"}
		})
	}}
	return kit.Scroll(facts, registrations)
}

// maker is who made the device and which one it is. Some models start with their maker's name.
func maker(d Device) string {
	if strings.HasPrefix(strings.ToLower(d.Model), strings.ToLower(d.Manufacturer)) {
		return d.Model
	}
	return strings.TrimSpace(d.Manufacturer + " " + d.Model)
}

func (d *devicePage) revoke() {
	v := core.Untracked(d.cx, d.now)
	name := deviceName(d.page.cx, v)
	d.confirm.Ask(locales.RevokeTitle(d.page.cx, name), locales.RevokeText(d.page.cx), locales.Revoke(d.page.cx), func(ctx context.Context) error { return d.client.Revoke(ctx, d.AccountID, d.id) }, func() {
		kit.Notify(d.page.cx, locales.Revoked(d.page.cx))
		v.Active = 0
		d.settled(v)
	})
}

func (d *devicePage) restore(registration string) {
	v := core.Untracked(d.cx, d.now)
	d.restoring.Run(func(ctx context.Context) error { return d.client.Restore(ctx, d.AccountID, registration) }, func() {
		kit.Notify(d.page.cx, locales.Restored(d.page.cx))
		v.Active++
		d.settled(v)
	})
}

// settled shows what a change made of the device, here and in the list.
func (d *devicePage) settled(v Device) {
	kit.Settle(d.cx, d.device, v)
	d.registrations.Refetch()
	d.page.changed(v, false)
}

func (d *devicePage) remove() {
	v := core.Untracked(d.cx, d.now)
	name := deviceName(d.page.cx, v)
	d.confirm.Ask(locales.DeleteTitle(d.page.cx, name), locales.DeleteDeviceText(d.page.cx), kit.DeleteLabel(d.page.cx), func(ctx context.Context) error { return d.client.DeleteDevice(ctx, d.AccountID, d.id) }, func() {
		kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
		d.page.changed(v, true)
		d.drop(d.key)
	})
}
