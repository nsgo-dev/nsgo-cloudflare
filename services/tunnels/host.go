package tunnels

import (
	"context"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels/locales"
)

// codeScheme is what a service that answers with a status of its own starts with.
const codeScheme = "http_status:"

// schemes are the services the dialog offers, by what they start with, and what their address looks like. A service that starts with none of them, such as cloudflared's own, is typed whole.
var schemes = []struct{ prefix, name, example string }{
	{"http://", "HTTP", "localhost:8080"},
	{"https://", "HTTPS", "localhost:8443"},
	{"tcp://", "TCP", "localhost:5432"},
	{"ssh://", "SSH", "localhost:22"},
	{"rdp://", "RDP", "localhost:3389"},
	{"smb://", "SMB", "localhost:445"},
	{"unix:", "Unix", "/run/app.sock"},
	{"unix+tls:", "Unix (TLS)", "/run/app.sock"},
	{codeScheme, "", "404"},
}

// split parts a service into one of schemes, none for another, and the rest.
func split(service string) (scheme, address string) {
	for _, s := range schemes {
		if rest, ok := strings.CutPrefix(service, s.prefix); ok {
			return s.prefix, rest
		}
	}
	return "", service
}

// speaks reports whether the connector sends requests over HTTP to a service of this scheme, and whether through TLS.
func speaks(scheme string) (http, tls bool) {
	switch scheme {
	case "http://", "unix:":
		return true, false
	case "https://", "unix+tls:":
		return true, true
	}
	return false, false
}

// hostForm is the dialog that adds and edits a hostname, and the service of the catch-all.
type hostForm struct {
	d    *detail
	open *core.Signal[bool]
	// old is the hostname the dialog edits, empty for a new one; catchAll is whether it edits the catch-all instead.
	old      *core.Signal[Host]
	catchAll *core.Signal[bool]

	hostname, path, scheme, address *core.Signal[string]
	hostHeader, serverName          *core.Signal[string]
	noVerify                        *core.Signal[bool]
	// record is whether to make the DNS record, nil until the user says: a hostname that is new here needs one.
	record *core.Signal[*bool]
	zones  *core.Resource[[]Zone]
	// wanted turns true with the first dialog, so that a page that only shows never asks for the zones.
	wanted *core.Signal[bool]
	// saved is the configuration after the last save.
	saved Config
}

func newHostForm(d *detail) *hostForm {
	f := &hostForm{d: d, open: core.NewSignal(d.cx, false), old: core.NewSignalFunc(d.cx, Host{}, nil), catchAll: core.NewSignal(d.cx, false), hostname: core.NewSignal(d.cx, ""), path: core.NewSignal(d.cx, ""),
		scheme: core.NewSignal(d.cx, schemes[0].prefix), address: core.NewSignal(d.cx, ""), hostHeader: core.NewSignal(d.cx, ""), serverName: core.NewSignal(d.cx, ""), noVerify: core.NewSignal(d.cx, false), record: core.NewSignal[*bool](d.cx, nil), wanted: core.NewSignal(d.cx, false)}
	f.zones = core.NewResource(d.cx, func() (struct{}, bool) { return struct{}{}, f.wanted.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Zone, error) {
		return d.client.Zones(ctx, d.AccountID)
	})
	return f
}

// edit opens the dialog on h, a new hostname when it is empty.
func (f *hostForm) edit(h Host) {
	if h.Service == "" {
		h = core.Untracked(f.d.cx, func() Host { config, _ := f.d.config.Get(); return config.blank() })
	}
	f.catchAll.Set(false)
	f.old.Set(h)
	f.hostname.Set(h.Hostname)
	f.path.Set(h.Path)
	f.hostHeader.Set(h.Origin.HostHeader)
	f.serverName.Set(h.Origin.ServerName)
	f.noVerify.Set(h.Origin.NoTLSVerify)
	f.record.Set(nil)
	f.wanted.Set(true)
	f.setService(h.Service)
	f.open.Set(true)
}

// editCatchAll opens the dialog on the catch-all's service.
func (f *hostForm) editCatchAll(service string) {
	f.catchAll.Set(true)
	f.setService(service)
	f.open.Set(true)
}

func (f *hostForm) setService(service string) {
	if service == "" {
		service = schemes[0].prefix
	}
	scheme, address := split(service)
	f.scheme.Set(scheme)
	f.address.Set(address)
}

// typed takes the address as typed; a whole URL pasted into it picks its scheme too.
func (f *hostForm) typed(text string) {
	if scheme, address := split(strings.TrimSpace(text)); scheme != "" {
		f.scheme.Set(scheme)
		f.address.Set(address)
		return
	}
	f.address.Set(text)
}

// result is the hostname the fields describe.
func (f *hostForm) result() Host {
	h := f.old.Get()
	// Left alone, the name stays as the configuration has it, in whatever case.
	if name := f.hostname.Get(); name != h.Hostname {
		h.Hostname = input.Host(name)
	}
	h.Path = strings.TrimSpace(f.path.Get())
	address := strings.TrimSpace(f.address.Get())
	if f.scheme.Get() == codeScheme {
		address = input.Narrow(address)
	}
	h.Service = f.scheme.Get() + address
	// What the scheme has no field for stays as it was, whatever was typed before another scheme was picked.
	http, tls := speaks(f.scheme.Get())
	if text := f.hostHeader.Get(); http && text != h.Origin.HostHeader {
		h.Origin.HostHeader = strings.TrimSpace(input.Narrow(text))
	}
	if tls {
		h.Origin.NoTLSVerify = f.noVerify.Get()
		if text := f.serverName.Get(); text != h.Origin.ServerName {
			h.Origin.ServerName = input.Host(text)
		}
	}
	return h
}

func (f *hostForm) valid() bool {
	address := strings.TrimSpace(f.address.Get())
	if address == "" || strings.ContainsAny(address, " \t") {
		return false
	}
	if code, ok := input.Number(address); f.scheme.Get() == codeScheme && (!ok || code < 100 || code > 999) {
		return false
	}
	if f.catchAll.Get() {
		return true
	}
	h := f.result()
	return !h.catchesAll() && !strings.ContainsAny(h.Hostname, " /:") && !hasPath(f.hostname.Get()) && !strings.ContainsAny(h.Origin.HostHeader+h.Origin.ServerName, " \t/")
}

// hasPath reports whether what was typed as a hostname goes on after its host, which the path's field is for: without it the hostname would give out the whole service.
func hasPath(name string) bool {
	name = strings.TrimSpace(input.Narrow(name))
	if _, rest, ok := strings.Cut(name, "://"); ok {
		name = rest
	}
	_, path, _ := strings.Cut(name, "/")
	return path != ""
}

// zone is where the hostname's DNS record goes, false when the account has no such zone.
func (f *hostForm) zone() (Zone, bool) {
	list, _ := f.zones.Get()
	return ZoneOf(list, f.result().Hostname)
}

// records reports whether saving makes the DNS record too.
func (f *hostForm) records() bool {
	if _, ok := f.zone(); !ok || f.catchAll.Get() {
		return false
	}
	if choice := f.record.Get(); choice != nil {
		return *choice
	}
	return f.result().Hostname != f.old.Get().Hostname
}

func (f *hostForm) submit() func(ctx context.Context) error {
	d := f.d
	service := core.Untracked(d.cx, f.result).Service
	if f.catchAll.GetUntracked() {
		return d.configure(func(c *Config) error { c.CatchAll = service; return nil }, &f.saved)
	}
	old, next := f.old.GetUntracked(), core.Untracked(d.cx, f.result)
	configure := d.configure(func(c *Config) error {
		i := c.Index(old)
		if i < 0 {
			// An earlier try may have saved it and lost the answer.
			i = c.Index(next)
		}
		switch {
		case i >= 0:
		case old.Service == "":
			i = len(c.Hosts)
			c.Hosts = append(c.Hosts, c.blank())
		default:
			return errGone
		}
		// The settings as they are now, not as the page last saw them, but for those changed here.
		made, now := next, c.Hosts[i]
		made.fields, made.Origin = now.fields, now.Origin.merged(old.Origin, next.Origin)
		c.Hosts[i] = made
		return nil
	}, &f.saved)
	records := core.Untracked(d.cx, f.records)
	zone := core.Untracked(d.cx, func() Zone { z, _ := f.zone(); return z })
	return func(ctx context.Context) error {
		// The record goes first: making it again is harmless when what follows fails, and a hostname added twice is not.
		if records {
			if err := d.client.Route(ctx, zone.ID, next.Hostname, d.id); err != nil {
				return err
			}
		}
		return configure(ctx)
	}
}

// Render implements core.Node.
func (f *hostForm) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		d := f.d
		old := f.old.Get()
		form := kit.Form{Open: f.open, TestID: "host-form", Valid: f.valid, Submit: f.submit, Reload: d.config.Refetch}
		if f.catchAll.Get() {
			form.Title = locales.CatchAll(cx)
			form.Fields = []core.Node{f.service(cx)}
			form.Done = func() {
				kit.Settle(d.cx, d.config, f.saved)
				kit.Notify(d.cx, locales.CatchAllSaved(d.cx))
			}
			return form
		}
		form.Title = locales.AddHostname(cx)
		if old.Service != "" {
			form.Title = locales.EditHostname(cx)
			form.Danger = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "host-delete", OnPress: func() {
				f.open.Set(false)
				d.removal.ask(old)
			}}
		}
		form.Fields = []core.Node{scrolled(
			kit.TextField(locales.Hostname(cx), f.hostname, ui.Input{Placeholder: "app.example.com", AutoFocus: old.Service == "", TestID: "host-name"}),
			kit.TextField(locales.PathHint(cx), f.path, ui.Input{Placeholder: "^/api/", TestID: "host-path"}),
			f.service(cx), f.origin(cx), f.settings(cx, old), f.dns(cx),
		)}
		form.Done = func() {
			kit.Settle(d.cx, d.config, f.saved)
			kit.Notify(d.cx, locales.Saved(d.cx))
		}
		return form
	})
}

// service is the field of the service's type and address.
func (f *hostForm) service(cx *core.Scope) core.Node {
	options := make([]ui.Option[string], 0, len(schemes)+1)
	for _, s := range schemes {
		name := s.name
		if s.prefix == codeScheme {
			name = locales.StatusCode(cx)
		}
		options = append(options, ui.Option[string]{Value: s.prefix, Label: name})
	}
	options = append(options, ui.Option[string]{Label: locales.Other(cx)})
	return kit.Field{Label: locales.Service(cx), Control: core.HStack(core.Style{Gap: 8},
		ui.Select[string]{Options: options, Value: f.scheme.Get, OnChange: f.scheme.Set, Label: locales.ServiceType(cx), Style: core.Style{Width: core.Pt(128), FlexShrink: core.NoShrink}, TestID: "host-scheme"},
		kit.Entry{Input: ui.Input{Value: f.address.Get, OnChange: f.typed, Label: locales.Address(cx), NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "host-address",
			Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
			PlaceholderFunc: func() string {
				for _, s := range schemes {
					if s.prefix == f.scheme.Get() {
						return s.example
					}
				}
				return "bastion"
			}}})}
}

// scrolled holds fields that may be taller than the window, whose buttons they would push out.
func scrolled(fields ...core.Node) core.Node {
	return core.Scroll{Style: core.Style{FlexShrink: core.Shrink(1), MinHeight: core.Pt(0)}, Children: []core.Node{core.VStack(core.Style{Gap: 12}, fields...)}}
}

// switched is a dialog's row of a switch.
func switched(label string, on *core.Signal[bool], id string) core.Node {
	return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween},
		core.Text{Content: label, Style: ui.TypeBody.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)})},
		ui.Switch{Label: label, Checked: on.Get, OnChange: on.Set, TestID: id})
}

// origin is how the connector speaks to the service, for what the service's scheme speaks.
func (f *hostForm) origin(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		http, tls := speaks(f.scheme.Get())
		var fields core.Group
		if tls {
			fields = append(fields, switched(locales.NoTlsVerify(cx), f.noVerify, "host-no-verify"),
				kit.TextField(locales.ServerName(cx), f.serverName, ui.Input{Placeholder: "origin.example.com", TestID: "host-server-name"}))
		}
		if http {
			fields = append(fields, kit.TextField(locales.HostHeader(cx), f.hostHeader, ui.Input{Placeholder: "app.internal", TestID: "host-header"}))
		}
		return fields
	})
}

// settings are h's origin settings that the dialog has no field for, and keeps.
func (f *hostForm) settings(cx *core.Scope, h Host) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		http, tls := speaks(f.scheme.Get())
		kept := slices.DeleteFunc(h.Settings(), func(s Setting) bool {
			return tls && (s.Name == "noTLSVerify" || s.Name == "originServerName") || http && s.Name == "httpHostHeader"
		})
		if len(kept) == 0 {
			return core.Group{}
		}
		return pairs(locales.OriginSettings(cx), "host-settings", kept)
	})
}

// pairs is a box of names with their values, to read.
func pairs(label, id string, settings []Setting) core.Node {
	code := ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})
	rows := make([]core.Node, 0, len(settings))
	for _, s := range settings {
		rows = append(rows, core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart, JustifyContent: core.JustifySpaceBetween},
			core.Text{Content: s.Name, Style: code.Merge(core.Style{FlexShrink: core.NoShrink})},
			core.Text{Content: s.Value, Selectable: core.SelectableOn, Style: code.Merge(core.Style{FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), Color: core.ColorText, TextAlign: core.TextAlignEnd})}))
	}
	return kit.Field{Label: label, Control: core.View{TestID: id, Children: rows,
		Style: core.Style{Gap: 4, Padding: core.Symmetric(8, 10), Background: ui.ColorInset, CornerRadius: ui.RadiusControl}}}
}

// dns offers the hostname's DNS record, or says why there is none to offer.
func (f *hostForm) dns(cx *core.Scope) core.Node {
	named := core.NewMemo(cx, func() bool { h := f.result().Hostname; return strings.Contains(strings.TrimPrefix(h, "*."), ".") })
	zone := core.NewMemo(cx, func() Zone { z, _ := f.zone(); return z })
	note := func(cx *core.Scope, text func() string) core.Node {
		return core.Text{ContentFunc: text, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "host-no-zone"}
	}
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if !named.Get() {
			return core.Group{}
		}
		if err := f.zones.Err(); err != nil {
			return note(cx, func() string { return locales.ZonesFailed(cx, kit.Explain(cx, err)) })
		}
		if _, ok := f.zones.Get(); !ok {
			return ui.Skeleton{Lines: 1}
		}
		zone := zone.Get()
		if zone.ID == "" {
			return note(cx, func() string { return locales.NoZone(cx) })
		}
		text := locales.DnsRecord(cx, zone.Name)
		return core.HStack(core.Style{Gap: 12, JustifyContent: core.JustifySpaceBetween},
			core.VStack(core.Style{Gap: 2, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)},
				core.Text{Content: text, Style: ui.TypeBody},
				core.Text{Content: "CNAME " + Address(f.d.id), MaxLines: 1, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}),
			ui.Switch{Label: text, Checked: f.records, OnChange: func(on bool) { f.record.Set(&on) }, TestID: "host-dns"})
	})
}
