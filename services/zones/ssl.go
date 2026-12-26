package zones

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// SSL is a zone's page of encryption settings and of the certificates at Cloudflare's edge and on the zone's own server. It fills what holds it.
type SSL struct {
	Session *session.Session
	ZoneID  string
	// ZoneName and AccountID are for the way to Cloudflare's dashboard: without a name there is none, and without an account the dashboard asks for it. A new certificate for the server is for ZoneName and the hosts one level under it, unless the user says otherwise.
	ZoneName, AccountID string
	// NoUploads leaves out the certificates from elsewhere, which the Free and Pro plans do not take.
	NoUploads bool
	// Back, when set, puts a back button before the title.
	Back func()
}

// Render implements core.Node.
func (v SSL) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

func (v SSL) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	s := newSettings(cx, client, v.ZoneID, SSLMode, AlwaysUseHTTPS, AutomaticHTTPSRewrites, OpportunisticEncryption, MinTLSVersion, TLS13, SecurityHeader)
	certificates := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Certificate, error) {
		return client.Certificates(ctx, v.ZoneID)
	})
	universal := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (bool, error) {
		return client.UniversalSSL(ctx, v.ZoneID)
	})
	header, confirm := core.NewSignal(cx, false), kit.NewConfirm(cx)
	origin := newOrigins(cx, client, v.ZoneID, v.ZoneName, confirm)
	clients := newClientCertificates(cx, client, v.ZoneID, v.ZoneName, confirm)
	var custom *customCertificates
	if !v.NoUploads {
		custom = newCustomCertificates(cx, client, v.ZoneID, confirm)
	}
	refresh := func() {
		certificates.Refetch()
		universal.Refetch()
		origin.list.Refetch()
		clients.refetch()
		if custom != nil {
			custom.list.Refetch()
		}
	}
	page := s.page(cx, locales.Ssl(cx), "ssl", kit.DashSSL.In(v.AccountID, v.ZoneName), v.Back, refresh, func(cx *core.Scope) []core.Node {
		uploaded := core.Node(core.Group{})
		if custom != nil {
			uploaded = custom.section(cx)
		}
		return []core.Node{
			modes(cx, s),
			ui.FormSection{Title: locales.Connections(cx), Children: []core.Node{
				s.toggle(locales.AlwaysHttps(cx), AlwaysUseHTTPS),
				s.toggle(locales.Rewrites(cx), AutomaticHTTPSRewrites),
				s.toggle(locales.Opportunistic(cx), OpportunisticEncryption),
				s.toggle(locales.Tls13(cx), TLS13),
				s.choice(locales.MinTls(cx), MinTLSVersion, []ui.Option[string]{{Value: "1.0", Label: "TLS 1.0"}, {Value: "1.1", Label: "TLS 1.1"}, {Value: "1.2", Label: "TLS 1.2"}, {Value: "1.3", Label: "TLS 1.3"}}),
				s.hstsRow(cx, header),
			}},
			certificateList(cx, client, v.ZoneID, certificates, custom, universalRow(cx, client, v.ZoneID, universal, certificates.Refetch, confirm), advancedRow(cx, kit.DashEdgeCerts.In(v.AccountID, v.ZoneName))),
			uploaded,
			origin.section(cx),
			clients.section(cx),
		}
	})
	dialogs := core.Group{s.hstsForm(cx, header), origin.dialogs(cx), clients.dialogs(cx)}
	if custom != nil {
		dialogs = append(dialogs, custom.dialogs(cx))
	}
	return core.Group{page, dialogs, confirm}
}

// universalRow is the switch of the zone's own certificate, which asks before it goes. changed runs after either.
func universalRow(cx *core.Scope, client *Client, zoneID string, universal *core.Resource[bool], changed func(), confirm *kit.Confirm) core.Node {
	task := kit.NewTask(cx)
	set := func(on bool) (work func(ctx context.Context) error, done func()) {
		return func(ctx context.Context) error { return client.SetUniversalSSL(ctx, zoneID, on) }, func() {
			kit.Settle(cx, universal, on)
			changed()
		}
	}
	return ui.FormRow{Title: "Universal SSL", TestID: "universal-row", DetailFunc: func() string {
		if err := universal.Err(); err != nil {
			return kit.Explain(cx, err)
		}
		return ""
	}, Control: ui.Switch{Label: "Universal SSL", TestID: "universal", Checked: func() bool { on, _ := universal.Get(); return on },
		Disabled: func() bool { _, ok := universal.Get(); return !ok || universal.Err() != nil || task.Busy() }, OnChange: func(on bool) {
			work, done := set(on)
			if on {
				task.Run(work, done)
				return
			}
			confirm.Ask(locales.UniversalTitle(cx), locales.UniversalText(cx), locales.TurnOff(cx), work, done)
		}}}
}

// advancedRow leads to where a certificate for other hosts can be ordered, which costs money and is therefore not done here. There is none without an address.
func advancedRow(cx *core.Scope, address string) core.Node {
	if address == "" {
		return core.Group{}
	}
	return kit.Row(ui.FormRow{Title: locales.OrderAdvanced(cx), Detail: locales.OrderAdvancedDetail(cx), Variant: ui.FormRowAccent, TestID: "order-advanced", Control: core.Icon{SVGFunc: lucide.ExternalLink, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: core.ColorTextMuted}}, OnPress: func() { cx.OpenURL(address, nil) }})
}

// modes is how a visitor's request goes on to the origin, one of which holds.
func modes(cx *core.Scope, s *settings) core.Node {
	mode := func(value, title, detail string) core.Node {
		checked := func() bool { return s.value(SSLMode) == value }
		return kit.Row(ui.FormRow{Title: title, Detail: detail, Role: core.RoleRadio, Checked: checked, TestID: "ssl-" + value,
			OnPress: func() { s.change(SSLMode, value) }, Disabled: func() bool { return s.locked(SSLMode) },
			Control: core.Icon{SVGFunc: lucide.Check, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorAccent}, StyleFunc: func() core.Style {
				if checked() {
					return core.Style{Opacity: core.Alpha(1)}
				}
				return core.Style{Opacity: core.Alpha(0)}
			}}})
	}
	return ui.RadioGroup{Label: locales.Encryption(cx), Style: core.Style{Gap: 0}, Children: []core.Node{
		ui.FormSection{Title: locales.Encryption(cx), FooterFunc: func() string { return s.reason(SSLMode) }, Children: []core.Node{
			mode(Off, locales.SslOff(cx), locales.SslOffDetail(cx)),
			mode("flexible", locales.SslFlexible(cx), locales.SslFlexibleDetail(cx)),
			mode("full", locales.SslFull(cx), locales.SslFullDetail(cx)),
			mode("strict", locales.SslStrict(cx), locales.SslStrictDetail(cx)),
			// Only an Enterprise zone has it, set in the dashboard.
			core.Show{When: func() bool { return s.value(SSLMode) == "origin_pull" }, Then: func(cx *core.Scope) core.Node {
				return mode("origin_pull", locales.SslOriginPull(cx), locales.SslOriginPullDetail(cx))
			}},
		}},
	}}
}

// certificateList is what Cloudflare serves visitors but for what custom lists, between first and last.
func certificateList(cx *core.Scope, client *Client, zoneID string, certificates *core.Resource[[]Certificate], custom *customCertificates, first, last core.Node) core.Node {
	open, shown := core.NewSignal(cx, false), core.NewSignalFunc(cx, Certificate{}, nil)
	task := kit.NewTask(cx)
	task.Follow(open)
	retry := func(c Certificate) {
		task.RunQuiet(func(ctx context.Context) error { return client.RetryCertificate(ctx, zoneID, c) }, func() {
			open.Set(false)
			kit.Notify(cx, locales.Validating(cx))
			certificates.Refetch()
		})
	}
	row := func(cx *core.Scope, item func() Certificate, _ func() int) core.Node {
		status := func() string { return certificateStatus(cx, item().Status) }
		return kit.Row(ui.FormRow{TitleFunc: func() string { return strings.Join(item().Hosts, ", ") }, TitleMaxLines: 1,
			DetailFunc: func() string {
				c := item()
				if c.Expires.IsZero() {
					return certificateType(cx, c.Type)
				}
				return locales.TypeUntil(cx, certificateType(cx, c.Type), date(cx, c.Expires))
			},
			Control: ui.Badge{TextFunc: status, VariantFunc: func() ui.BadgeVariant {
				switch s := item().Status; {
				case s == "active":
					return ui.BadgeSuccess
				case s == "expired", s == "inactive", strings.HasSuffix(s, timedOut):
					return ui.BadgeDanger
				case strings.HasPrefix(s, "pending_"), s == "initializing":
					return ui.BadgeAccent
				}
				return ui.BadgeNeutral
			}},
			OnPress: func() { shown.Set(item()); open.Set(true) }, TestID: "certificate-" + item().ID}, status)
	}
	return core.Group{
		ui.FormSection{Title: locales.Certificates(cx), Children: []core.Node{
			first,
			// Rendered here, since a section draws lines between the rows of a region but sees a component as one row.
			kit.Async[[]Certificate]{Resource: certificates, IsEmpty: func(l []Certificate) bool { return len(l) == 0 },
				Empty: kit.Blank{Icon: lucide.ShieldOff, Title: locales.NoCertificates(cx), TestID: "no-certificates"},
				Then: func(_ *core.Scope, get func() []Certificate) core.Node {
					return core.Each(func() []Certificate { return slices.DeleteFunc(slices.Clone(get()), custom.has) }, func(c Certificate) string { return c.ID }, row)
				}}.Render(cx),
			last,
		}},
		core.Dynamic(func(cx *core.Scope) core.Node {
			c := shown.Get()
			fact := func(title, text string) core.Node {
				if text == "" {
					return nil
				}
				return ui.FormRow{Title: title, Value: func() string { return text }}
			}
			facts := []core.Node{fact(locales.Status(cx), certificateStatus(cx, c.Status)), fact(locales.Kind(cx), certificateType(cx, c.Type)),
				fact(locales.Authority(cx), authority(c.Authority)), fact(locales.Validation(cx), strings.ToUpper(c.Validation))}
			if !c.Expires.IsZero() {
				facts = append(facts, fact(locales.Expires(cx), date(cx, c.Expires)))
			}
			facts = slicesWithoutNil(facts)
			sections := []core.Node{ui.FormSection{Children: facts}}
			hosts := make([]core.Node, len(c.Hosts))
			for i, h := range c.Hosts {
				hosts[i] = ui.FormRow{Title: h}
			}
			if len(hosts) > 0 {
				sections = append(sections, ui.FormSection{Title: locales.Hosts(cx), Children: hosts})
			}
			if len(c.Problems) > 0 {
				sections = append(sections, core.Text{Content: strings.Join(c.Problems, "\n"), Role: core.RoleAlert, Selectable: core.SelectableOn, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})})
			}
			if c.Retriable() {
				sections = append(sections, ui.Button{Text: locales.ValidateAgain(cx), Variant: ui.ButtonSecondary, Busy: task.Busy, OnPress: func() { retry(c) }, TestID: "validate"})
			}
			sections = append(sections, core.Show{When: func() bool { return task.Err() != nil }, Then: func(cx *core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return kit.Explain(cx, task.Err()) }, Role: core.RoleAlert, TestID: "validate-error", Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger})}
			}})
			return kit.Info{Open: open, Title: locales.Certificate(cx), TestID: "certificate", Children: sections}
		}),
	}
}

func slicesWithoutNil(nodes []core.Node) []core.Node {
	var out []core.Node
	for _, n := range nodes {
		if n != nil {
			out = append(out, n)
		}
	}
	return out
}

func date(cx *core.Scope, t time.Time) string {
	return i18n.FormatDate(cx.Env().Language(), t.Local(), i18n.DateOptions{Date: i18n.MediumStyle})
}

func certificateType(cx *core.Scope, t string) string {
	switch t {
	case "universal":
		return locales.CertUniversal(cx)
	case "advanced":
		return locales.CertAdvanced(cx)
	case "total_tls":
		return "Total TLS"
	case "sni_custom", "legacy_custom", "mh_custom":
		return locales.CertCustom(cx)
	case "managed_hostname":
		return locales.CertHostname(cx)
	case "keyless":
		return "Keyless SSL"
	}
	return t
}

// authority is who issued a certificate by name; a custom one's issuer is written as it is.
func authority(a string) string {
	switch a {
	case "google":
		return "Google Trust Services"
	case "lets_encrypt":
		return "Let's Encrypt"
	case "ssl_com":
		return "SSL.com"
	}
	return a
}

func certificateStatus(cx *core.Scope, s string) string {
	switch s {
	case "active":
		return locales.CertActive(cx)
	case "expired":
		return locales.CertExpired(cx)
	case "inactive":
		return locales.CertInactive(cx)
	case "backup_issued":
		return locales.CertBackup(cx)
	case "initializing", "pending_validation", "pending_issuance", "pending_deployment":
		return locales.CertPending(cx)
	}
	if strings.HasSuffix(s, timedOut) {
		return locales.CertTimedOut(cx)
	}
	// The rest pass by in minutes: their own words say them well enough.
	return strings.ReplaceAll(s, "_", " ")
}
