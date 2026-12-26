package vpc

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/vpc/locales"
)

// form is the dialog that creates a service, or edits one that has an ID.
type form struct {
	*page
	shown *core.Signal[bool]
	// old is what the fields started from, saved receives the service as Cloudflare then keeps it, and reload loads what shows it again when that cannot be told.
	old                            *core.Signal[Service]
	saved                          func(Service)
	reload                         func()
	name, kind, host, tunnelID     *core.Signal[string]
	httpPort, httpsPort, tcpPort   *core.Signal[string]
	protocol, mode, ca, clientCert *core.Signal[string]
	resolvers                      *kit.Tags
}

func newForm(p *page) *form {
	text := func() *core.Signal[string] { return core.NewSignal(p.cx, "") }
	return &form{page: p, shown: core.NewSignal(p.cx, false), old: core.NewSignalFunc(p.cx, Service{}, nil), name: text(), kind: text(), host: text(), tunnelID: text(), httpPort: text(), httpsPort: text(), tcpPort: text(),
		protocol: text(), mode: text(), ca: text(), clientCert: text(), resolvers: kit.NewTags(p.cx, nil, cleanResolvers)}
}

// cleanResolvers are the addresses typed or pasted, each once.
func cleanResolvers(tags, _ []string) []string {
	var list []string
	for _, tag := range tags {
		for _, word := range strings.FieldsFunc(input.Narrow(tag), func(r rune) bool { return r == ',' || r == '、' || r == ' ' || r == '\t' || r == '\n' }) {
			if !slices.Contains(list, word) {
				list = append(list, word)
			}
		}
	}
	return list
}

func isAddress(s string) bool { _, err := netip.ParseAddr(s); return err == nil }

func resolversText(cx *core.Scope, h Host) string {
	if len(h.Resolvers) == 0 {
		return locales.SystemResolver(cx)
	}
	return strings.Join(h.Resolvers, ", ")
}

// open shows the dialog on s, a new service when it has no ID, and gives saved what comes of it.
func (f *form) open(s Service, reload func(), saved func(Service)) {
	port := func(n int) string {
		if n == 0 {
			return ""
		}
		return strconv.Itoa(n)
	}
	f.saved, f.reload = saved, reload
	f.old.Set(s)
	f.name.Set(s.Name)
	f.kind.Set(string(s.Kind))
	f.host.Set(s.Host.String())
	f.tunnelID.Set(s.Host.TunnelID)
	f.resolvers.Set(slices.Clone(s.Host.Resolvers))
	f.httpPort.Set(port(s.HTTPPort))
	f.httpsPort.Set(port(s.HTTPSPort))
	f.tcpPort.Set(port(s.TCPPort))
	f.protocol.Set(s.Protocol)
	f.mode.Set(modeOf(s.TLS))
	f.ca.Set(s.TLS.CA)
	f.clientCert.Set(s.TLS.Client)
	f.shown.Set(true)
}

// modeOf is the mode a service has by itself when it has none.
func modeOf(t TLS) string {
	if t.Mode == "" {
		return string(VerifyFull)
	}
	return string(t.Mode)
}

// portOf reads a port, 0 for what is none.
func portOf(s string) int {
	if n, ok := input.Number(s); ok && n >= 1 && n <= MaxPort {
		return n
	}
	return 0
}

// place is the host the field says. One that nobody touched stays as it is, whatever Cloudflare took for a host.
func (f *form) place() (Host, bool) {
	text, old := strings.TrimSpace(f.host.Get()), f.old.Get().Host
	if text != "" && text == old.String() {
		return old, true
	}
	return ParseHost(text)
}

// filled is the service the fields say.
func (f *form) filled() Service {
	s := f.old.Get()
	s.Name, s.Kind = strings.TrimSpace(f.name.Get()), Kind(f.kind.Get())
	s.Host, _ = f.place()
	s.Host.TunnelID = strings.TrimSpace(f.tunnelID.Get())
	if s.Host.Name != "" {
		s.Host.Resolvers = f.resolvers.Get()
	}
	switch s.Kind {
	case HTTP:
		s.HTTPPort, s.HTTPSPort = portOf(f.httpPort.Get()), portOf(f.httpsPort.Get())
	case TCP:
		s.TCPPort, s.Protocol = portOf(f.tcpPort.Get()), f.protocol.Get()
	}
	t := TLS{Mode: Mode(f.mode.Get()), CA: strings.TrimSpace(f.ca.Get()), Client: strings.TrimSpace(f.clientCert.Get())}
	if t.Mode == VerifyNone {
		t.CA = ""
	}
	// Nothing is said of TLS where nothing was and all is as Cloudflare has it by itself.
	if s.TLS != (TLS{}) || t != (TLS{Mode: VerifyFull}) {
		s.TLS = t
	}
	return s
}

func same(a, b Service) bool {
	return a.Name == b.Name && a.Kind == b.Kind && a.Host.Equal(b.Host) && a.HTTPPort == b.HTTPPort && a.HTTPSPort == b.HTTPSPort && a.TCPPort == b.TCPPort && a.Protocol == b.Protocol && a.TLS == b.TLS
}

// badPort reports whether s is neither a port nor nothing.
func badPort(s string) bool { return strings.TrimSpace(s) != "" && portOf(s) == 0 }

func (f *form) valid() bool {
	s := f.filled()
	host, ok := f.place()
	return s.Name != "" && ok && s.Host.TunnelID != "" && (host.Name == "" || !slices.ContainsFunc(f.resolvers.Get(), func(r string) bool { return !isAddress(r) })) &&
		(s.Kind != HTTP || !badPort(f.httpPort.Get()) && !badPort(f.httpsPort.Get())) && (s.Kind != TCP || s.TCPPort > 0) && !same(s, f.old.Get())
}

// merge puts into now what the dialog changed from old to next, and reports false when something of it was changed elsewhere too.
func merge(now *Service, old, next Service) bool {
	if !next.Host.Equal(old.Host) && !next.Host.Equal(now.Host) {
		if !now.Host.Equal(old.Host) {
			return false
		}
		now.Host = next.Host
	}
	return set(&now.Name, old.Name, next.Name) && set(&now.HTTPPort, old.HTTPPort, next.HTTPPort) && set(&now.HTTPSPort, old.HTTPSPort, next.HTTPSPort) && set(&now.TCPPort, old.TCPPort, next.TCPPort) &&
		set(&now.Protocol, old.Protocol, next.Protocol) && set(&now.TLS, old.TLS, next.TLS)
}

func set[T comparable](now *T, old, next T) bool {
	if next == old || next == *now {
		return true
	}
	if *now != old {
		return false
	}
	*now = next
	return true
}

// Render implements core.Node.
func (f *form) Render(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		old := f.old.Get()
		var result Service
		title, action := locales.Edit(cx), ""
		if old.ID == "" {
			title, action = locales.Add(cx), locales.Create(cx)
		}
		return kit.Form{Open: f.shown, Title: title, Action: action, TestID: "service-form", Reload: func() { f.reload() }, Valid: f.valid, Unsaved: func() bool { return !same(f.filled(), old) }, Fields: f.fields(cx, old),
			Submit: func() func(ctx context.Context) error {
				next := core.Untracked(cx, f.filled)
				changed := locales.ChangedElsewhere(cx)
				return func(ctx context.Context) (err error) {
					if old.ID == "" {
						result, err = f.client.Create(ctx, f.AccountID, next)
						return err
					}
					result, err = f.client.Update(ctx, f.AccountID, old.ID, func(now *Service) error {
						if !merge(now, old, next) {
							return errors.New(changed)
						}
						return nil
					})
					return err
				}
			},
			Done: func() {
				f.services.Refetch()
				f.saved(result)
			}}
	})
}

func (f *form) fields(cx *core.Scope, old Service) []core.Node {
	full := core.Style{Width: core.Pct(100)}
	half := core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), FlexBasis: core.Pt(0), MinWidth: core.Pt(0)}
	port := func(label string, s *core.Signal[string], hint, testID string) core.Node {
		in := kit.TextField(label, s, ui.Input{KeyboardType: core.KeyboardNumber, Placeholder: hint, TestID: testID, Invalid: func() bool { return badPort(s.Get()) }})
		in.Rule = locales.BadPort(cx)
		return in
	}
	host := kit.TextField(locales.Host(cx), f.host, ui.Input{KeyboardType: core.KeyboardURL, Placeholder: "db.internal, 10.0.0.5", TestID: "service-host", Invalid: func() bool {
		_, ok := f.place()
		return strings.TrimSpace(f.host.Get()) != "" && !ok
	}})
	host.Rule = locales.BadHost(cx)
	fields := []core.Node{kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: old.ID == "", TestID: "service-name"})}
	// Cloudflare documents no change of the kind.
	if old.ID == "" {
		kinds := []ui.Option[string]{{Value: string(HTTP), Label: "HTTP", TestID: "kind-http"}, {Value: string(TCP), Label: "TCP", TestID: "kind-tcp"}}
		fields = append(fields, kit.Field{Label: locales.Kind(cx), Control: ui.Tabs[string]{Label: locales.Kind(cx), Variant: ui.TabsSegmented, Equal: true, Options: kinds, Value: f.kind.Get, OnChange: f.kind.Set, TestID: "service-kind"}})
	}
	tunnel := picker{label: locales.Tunnel(cx), hint: locales.TunnelId(cx), choose: locales.ChooseTunnel(cx), none: locales.NoTunnels(cx), value: f.tunnelID, err: f.tunnels.Err, loading: f.tunnels.Loading, testID: "service-tunnel", options: func() []ui.Option[string] {
		var list []ui.Option[string]
		all, _ := f.tunnels.Get()
		for _, t := range all {
			list = append(list, ui.Option[string]{Value: t.ID, Label: t.Name})
		}
		return list
	}}
	resolvers := core.Show{When: func() bool { h, _ := f.place(); return h.Name != "" }, Then: func(cx *core.Scope) core.Node {
		bad := func() bool {
			return slices.ContainsFunc(f.resolvers.Entered(), func(r string) bool { return !isAddress(r) })
		}
		return kit.Field{Label: locales.Resolvers(cx), Invalid: bad, Rule: locales.BadResolver(cx), Control: f.resolvers.Input(ui.TagInput{Label: locales.Resolvers(cx), Placeholder: locales.SystemResolver(cx), Style: full, TestID: "service-resolvers", RemoveLabel: func(r string) string { return locales.RemoveResolver(cx, r) }})}
	}}
	ports := core.Dynamic(func(cx *core.Scope) core.Node {
		switch Kind(f.kind.Get()) {
		case HTTP:
			// A placeholder says 80 or 443 only while neither is set: one alone leaves the other scheme out.
			return core.VStack(core.Style{Gap: 6}, core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{
				core.VStack(half, port(locales.HttpPort(cx), f.httpPort, "", "service-http")), core.VStack(half, port(locales.HttpsPort(cx), f.httpsPort, "", "service-https"))}},
				core.Text{ContentFunc: func() string { return schemesText(cx, f.filled()) }, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "schemes"})
		case TCP:
			protocols := []ui.Option[string]{{Label: locales.AnyProtocol(cx)}, {Value: Postgres, Label: protocolText(Postgres), TestID: "protocol-postgresql"}, {Value: MySQL, Label: protocolText(MySQL)}}
			return core.View{Style: core.Style{Direction: core.Row, Gap: 12}, Children: []core.Node{core.VStack(half, port(locales.Port(cx), f.tcpPort, "", "service-port")),
				core.VStack(half, kit.Field{Label: locales.Protocol(cx), Control: ui.Select[string]{Options: withOld(protocols, old.Protocol, old.Protocol), Value: f.protocol.Get, OnChange: f.protocol.Set, Label: locales.Protocol(cx), Style: full, TestID: "service-protocol"}})}}
		}
		return core.Group{}
	})
	var modes []ui.Option[string]
	for _, m := range []Mode{VerifyFull, VerifyCA, VerifyNone} {
		modes = append(modes, ui.Option[string]{Value: string(m), Label: modeText(cx, m), TestID: "mode-" + string(m)})
	}
	return append(fields, tunnel, host, resolvers, ports,
		kit.Field{Label: locales.Verification(cx), Control: ui.Select[string]{Options: withOld(modes, string(old.TLS.Mode), string(old.TLS.Mode)), Value: f.mode.Get, OnChange: f.mode.Set, Label: locales.Verification(cx), Style: full, TestID: "service-mode"}},
		core.Show{When: func() bool { return Mode(f.mode.Get()) != VerifyNone }, Then: func(cx *core.Scope) core.Node {
			return f.certificatePicker(cx, locales.Ca(cx), locales.PublicCa(cx), f.ca, true, "service-ca")
		}},
		f.certificatePicker(cx, locales.ClientCertificate(cx), locales.NoClientCertificate(cx), f.clientCert, false, "service-client"))
}

// schemesText says which schemes an HTTP service takes, and at which ports.
func schemesText(cx *core.Scope, s Service) string {
	switch {
	case s.HTTPPort > 0 && s.HTTPSPort == 0:
		return locales.OnlyHttp(cx)
	case s.HTTPSPort > 0 && s.HTTPPort == 0:
		return locales.OnlyHttps(cx)
	case s.HTTPPort == 0:
		return locales.UsualPorts(cx)
	}
	return locales.BothSchemes(cx)
}

func (f *form) certificatePicker(cx *core.Scope, label, without string, value *core.Signal[string], ca bool, testID string) core.Node {
	return picker{label: label, hint: locales.CertificateId(cx), value: value, err: f.certificates.Err, loading: f.certificates.Loading, testID: testID, options: func() []ui.Option[string] {
		list := []ui.Option[string]{{Label: without}}
		all, _ := f.certificates.Get()
		for _, c := range all {
			if c.CA == ca {
				list = append(list, ui.Option[string]{Value: c.ID, Label: f.certificate(c.ID), TestID: testID + "-" + c.ID})
			}
		}
		return list
	}}
}

// withOld is options with the value a service has, when it is none of them.
func withOld(options []ui.Option[string], value, label string) []ui.Option[string] {
	if value == "" || slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == value }) {
		return options
	}
	return append(options, ui.Option[string]{Value: value, Label: label})
}

// picker chooses one of a list of the account's, or takes its ID where the token may not read the list.
type picker struct {
	label, hint string
	// choose and none are what the field says without a choice, and without anything to choose.
	choose, none string
	value        *core.Signal[string]
	err          func() error
	loading      func() bool
	options      func() []ui.Option[string]
	testID       string
}

// Render implements core.Node.
func (p picker) Render(*core.Scope) core.Node {
	return core.Show{When: func() bool { return p.err() != nil },
		Then: func(*core.Scope) core.Node {
			return kit.TextField(p.label, p.value, ui.Input{Placeholder: p.hint, TestID: p.testID + "-id"})
		},
		Else: func(*core.Scope) core.Node {
			options := func() []ui.Option[string] { now := p.value.Get(); return withOld(p.options(), now, now) }
			return kit.Field{Label: p.label, Control: ui.Select[string]{OptionsFunc: options, Value: p.value.Get, OnChange: p.value.Set, Label: p.label, Style: core.Style{Width: core.Pct(100)}, TestID: p.testID, Disabled: func() bool { return len(options()) == 0 },
				PlaceholderFunc: func() string {
					if len(options()) == 0 && !p.loading() {
						return p.none
					}
					return p.choose
				}}}
		}}
}
