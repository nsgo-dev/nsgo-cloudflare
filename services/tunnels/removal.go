package tunnels

import (
	"cmp"
	"context"
	"errors"
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// hostRemoval is the dialog that deletes a hostname, and offers to delete the DNS record that leads to it.
type hostRemoval struct {
	d    *detail
	open *core.Signal[bool]
	host *core.Signal[Host]
	// record is whether there is a DNS record for the hostname alone, and also whether to delete it.
	record *core.Resource[bool]
	also   *core.Signal[bool]
}

// place is where a hostname's DNS record may be.
type place struct {
	hostname string
	zone     Zone
}

func newHostRemoval(d *detail) *hostRemoval {
	r := &hostRemoval{d: d, open: core.NewSignal(d.cx, false), host: core.NewSignalFunc(d.cx, Host{}, nil), also: core.NewSignal(d.cx, false)}
	r.record = core.NewResource(d.cx, r.place, func(ctx context.Context, p place, _ core.ResourceInfo) (bool, error) {
		return d.client.Routed(ctx, p.zone.ID, p.hostname, d.id)
	})
	return r
}

// ask opens the dialog on h.
func (r *hostRemoval) ask(h Host) {
	r.host.Set(h)
	r.also.Set(false)
	r.record.Mutate(false)
	zones := r.d.host.zones
	if core.Untracked(r.d.cx, zones.Err) != nil {
		zones.Refetch()
	}
	r.d.host.wanted.Set(true)
	r.open.Set(true)
}

// place is where the DNS record is that goes with the hostname, false when there is none to look for: without a zone here, or while another path of the hostname needs it.
func (r *hostRemoval) place() (place, bool) {
	h := r.host.Get()
	config, _ := r.d.config.Get()
	if !r.open.Get() || h.Hostname == "" || config.named(h.Hostname) > 1 {
		return place{}, false
	}
	list, _ := r.d.host.zones.Get()
	zone, ok := ZoneOf(list, h.Hostname)
	return place{h.Hostname, zone}, ok
}

// Render implements core.Node.
func (r *hostRemoval) Render(cx *core.Scope) core.Node {
	d := r.d
	task := kit.NewTask(cx)
	task.Follow(r.open)
	cx.Effect(func() {
		if !r.open.Get() && task.Unsure() {
			d.config.Refetch()
		}
	})
	run := func() {
		h, again := r.host.GetUntracked(), task.Unsure()
		var where place
		var also bool
		cx.Untrack(func() { where, also = r.place() })
		also = also && r.also.GetUntracked()
		var saved Config
		var kept error
		configure := d.configure(func(c *Config) error {
			i := c.Index(h)
			switch {
			case i >= 0:
				c.Hosts = slices.Delete(c.Hosts, i, i+1)
			case !again:
				return errGone
			}
			// Without it, an earlier try deleted it and lost the answer: what is left is its record.
			// A path of the hostname added elsewhere since needs the record.
			also = also && c.named(h.Hostname) == 0
			return nil
		}, &saved)
		task.RunQuiet(func(ctx context.Context) error {
			if err := configure(ctx); err != nil {
				return err
			}
			// The record goes last: a hostname that stays needs it.
			if also {
				kept = d.client.Unroute(ctx, where.zone.ID, where.hostname, d.id)
			}
			return nil
		}, func() {
			r.open.Set(false)
			kit.Settle(d.cx, d.config, saved)
			if kept != nil {
				kit.Fail(d.cx, errors.New(locales.RecordKept(d.cx, kit.Explain(d.cx, kept))))
				return
			}
			kit.Notify(d.cx, locales.Removed(d.cx))
		})
	}
	title := func() string {
		h := r.host.Get()
		return locales.RemoveTitle(cx, cmp.Or(h.Hostname, locales.AnyHostname(cx))+h.Path)
	}
	kit.Covers(cx, r.open.Get)
	return ui.Dialog{Open: r.open.Get, OnOpenChange: func(open bool, _ base.Reason) { r.open.Set(open) }, Role: core.RoleAlertDialog, NoCloseOnBackdropPress: true, TestID: "remove-dialog",
		TitleFunc: title, DescriptionFunc: func() string { return locales.RemoveText(cx, r.host.Get().Service) },
		Children: []core.Node{
			r.offer(cx),
			core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return kit.Explain(cx, task.Err()) }, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger}), TestID: "remove-error"}
			}},
		},
		Footer: []core.Node{
			ui.Button{Text: kit.CancelLabel(cx), Variant: ui.ButtonSecondary, OnPress: func() { r.open.Set(false) }, TestID: "remove-cancel"},
			ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, Busy: task.Busy, OnPress: run, TestID: "remove-action"},
		}}
}

// offer is the choice to delete the DNS record too, or why it cannot be offered.
func (r *hostRemoval) offer(cx *core.Scope) core.Node {
	zones := r.d.host.zones
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if err := cmp.Or(zones.Err(), r.record.Err()); err != nil {
			return core.Text{Content: locales.RecordUnread(cx, kit.Explain(cx, err)), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "remove-unread"}
		}
		if zones.Loading() || r.record.Loading() {
			return ui.Skeleton{Lines: 1}
		}
		where, ok := r.place()
		if found, _ := r.record.Get(); !ok || !found {
			return core.Group{}
		}
		return ui.Checkbox{Text: locales.RemoveRecord(cx, where.zone.Name), Checked: r.also.Get, OnChange: r.also.Set, TestID: "remove-record"}
	})
}
