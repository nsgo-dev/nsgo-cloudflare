package zones

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

const (
	// maxOriginHosts is the most hosts an origin certificate has.
	maxOriginHosts = 200
	// expiresSoon is how long before its end a certificate says so: Cloudflare sends no word of it.
	expiresSoon = 30 * day
	// signingWait is how long to wait for a certificate once it was asked for.
	signingWait = time.Minute
	// pemWidth is a dialog's that shows a certificate, whose lines have 64 characters.
	pemWidth = 560
)

// origins are the certificates for the website's own server, with the dialogs that make, show and revoke one.
type origins struct {
	cx       *core.Scope
	client   *Client
	zoneName string
	list     *core.Resource[[]OriginCertificate]
	confirm  *kit.Confirm
	// What the form that makes one holds.
	creating *core.Signal[bool]
	hosts    *kit.Tags
	key      *core.Signal[string]
	days     *core.Signal[int]
	open     *core.Signal[bool]
	shown    *core.Signal[OriginCertificate]
	made     *madeKeys
}

func newOrigins(cx *core.Scope, client *Client, zoneID, zoneName string, confirm *kit.Confirm) *origins {
	o := &origins{cx: cx, client: client, zoneName: zoneName, confirm: confirm, creating: core.NewSignal(cx, false), hosts: kit.NewTags(cx, nil, cleanHosts), key: core.NewSignal(cx, KeyRSA), days: core.NewSignal(cx, 0),
		open: core.NewSignal(cx, false), shown: core.NewSignalFunc(cx, OriginCertificate{}, nil), made: newMadeKeys(cx, "origin")}
	o.list = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]OriginCertificate, error) {
		return client.OriginCertificates(ctx, zoneID)
	})
	return o
}

// cleanHosts are the hosts of tags as Cloudflare writes them, each once.
func cleanHosts(tags, _ []string) []string {
	list := []string{}
	for _, tag := range tags {
		for _, h := range strings.FieldsFunc(input.Narrow(tag), func(r rune) bool { return r == ',' || r == '、' || r == ' ' }) {
			if h = input.Host(h); h != "" && !slices.Contains(list, h) {
				list = append(list, h)
			}
		}
	}
	return list
}

// originHost reports whether a certificate can be for h, a domain or a wildcard for the hosts one level under one.
func originHost(h string) bool { return input.IsDomain(strings.TrimPrefix(h, "*.")) }

// fileOf names a file with c after its first host, without what a file's name ends in.
func fileOf(c OriginCertificate) string {
	name := ""
	if len(c.Hosts) > 0 {
		name = strings.TrimPrefix(c.Hosts[0], "*.")
	}
	return kit.FileName(name, "origin")
}

func (o *origins) create() {
	hosts := []string{}
	if o.zoneName != "" {
		hosts = []string{o.zoneName, "*." + o.zoneName}
	}
	o.hosts.Set(hosts)
	o.key.Set(KeyRSA)
	o.days.Set(slices.Max(OriginValidities))
	o.creating.Set(true)
}

func keyText(key string) string {
	switch key {
	case KeyRSA:
		return "RSA"
	case KeyECDSA:
		return "ECDSA"
	case "keyless-certificate":
		return "Keyless SSL"
	}
	return key
}

// expiry is the badge of a certificate that ends soon or has ended at expires, empty for the others.
func expiry(cx *core.Scope, expires time.Time) (string, ui.BadgeVariant) {
	switch left := time.Until(expires); {
	case expires.IsZero() || left > expiresSoon:
		return "", ui.BadgeNeutral
	case left > 0:
		return kit.FromNow(cx, expires), ui.BadgeWarn
	}
	return locales.CertExpired(cx), ui.BadgeDanger
}

func (o *origins) section(cx *core.Scope) core.Node {
	row := func(cx *core.Scope, item func() OriginCertificate, _ func() int) core.Node {
		badge := func() string { text, _ := expiry(cx, item().Expires); return text }
		return kit.Row(ui.FormRow{TitleFunc: func() string { return strings.Join(item().Hosts, ", ") }, TitleMaxLines: 1,
			DetailFunc: func() string {
				c := item()
				if c.Expires.IsZero() {
					return keyText(c.Key)
				}
				return locales.TypeUntil(cx, keyText(c.Key), date(cx, c.Expires))
			},
			Control: core.Show{When: func() bool { return badge() != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.Badge{TextFunc: badge, VariantFunc: func() ui.BadgeVariant { _, v := expiry(cx, item().Expires); return v }}
			}},
			OnPress: func() { o.shown.Set(item()); o.open.Set(true) }, TestID: "origin-" + item().ID}, badge)
	}
	return ui.FormSection{Title: locales.OriginCertificates(cx), TestID: "origin-certificates", Children: []core.Node{
		kit.Async[[]OriginCertificate]{Resource: o.list, Then: func(_ *core.Scope, get func() []OriginCertificate) core.Node {
			return core.Each(get, func(c OriginCertificate) string { return c.ID }, row)
		}}.Render(cx),
		ui.FormRow{Title: locales.CreateOrigin(cx), Variant: ui.FormRowAccent, OnPress: o.create, TestID: "create-origin"},
	}}
}

func (o *origins) dialogs(cx *core.Scope) core.Node {
	return core.Group{o.form(cx), o.made.dialog(cx, locales.OriginCertificate(cx), locales.KeyOnce(cx)), core.Dynamic(func(cx *core.Scope) core.Node { return o.info(cx, o.shown.Get()) })}
}

// info shows the certificate c, which can be had again as often as wanted, and revokes it.
func (o *origins) info(cx *core.Scope, c OriginCertificate) core.Node {
	facts := []core.Node{ui.FormRow{Title: locales.PrivateKey(cx), Value: func() string { return keyText(c.Key) }}}
	if !c.Expires.IsZero() {
		facts = append(facts, ui.FormRow{Title: locales.Expires(cx), Value: func() string { return date(cx, c.Expires) }})
	}
	hosts := make([]core.Node, len(c.Hosts))
	for i, h := range c.Hosts {
		hosts[i] = ui.FormRow{Title: h}
	}
	sections := []core.Node{ui.FormSection{Children: facts}}
	if len(hosts) > 0 {
		sections = append(sections, ui.FormSection{Title: locales.Hosts(cx), Children: hosts})
	}
	if c.PEM != "" {
		sections = append(sections, pemText(cx, o.cx, locales.Certificate(cx), "origin-pem", fileOf(c)+".pem", func() string { return c.PEM }, kit.CopyButton(cx, locales.Certificate(cx), func() string { return c.PEM })))
	}
	return kit.Info{Open: o.open, Title: locales.OriginCertificate(cx), Width: pemWidth, TestID: "origin", Children: sections,
		Danger: ui.Button{Text: locales.Revoke(cx), Variant: ui.ButtonDanger, TestID: "revoke-origin", OnPress: func() {
			o.open.Set(false)
			o.confirm.Ask(locales.RevokeTitle(o.cx, strings.Join(c.Hosts, ", ")), locales.RevokeText(o.cx), locales.RevokeShort(o.cx), func(ctx context.Context) error { return o.client.RevokeOriginCertificate(ctx, c.ID) }, func() {
				kit.Notify(o.cx, locales.Revoked(o.cx))
				o.list.Refetch()
			})
		}}}
}

func (o *origins) form(cx *core.Scope) core.Node {
	// Two requests may go at once, whose certificates must not swap keys.
	made := make(chan madeKey, 8)
	full := core.Style{Width: core.Pct(100)}
	keys := []ui.Option[string]{{Value: KeyRSA, Label: "RSA 2048"}, {Value: KeyECDSA, Label: "ECDSA P-256"}}
	days := make([]ui.Option[int], len(OriginValidities))
	for i, d := range OriginValidities {
		days[i] = ui.Option[int]{Value: d, Label: kit.Length(cx, time.Duration(d)*day)}
	}
	wrong := func(hosts []string) bool {
		return slices.ContainsFunc(hosts, func(h string) bool { return !originHost(h) })
	}
	return kit.Form{Open: o.creating, Title: locales.CreateOrigin(cx), Action: locales.CreateShort(cx), TestID: "origin-form", Reload: o.list.Refetch,
		Valid: func() bool {
			hosts := o.hosts.Get()
			return len(hosts) > 0 && len(hosts) <= maxOriginHosts && !wrong(hosts)
		},
		Fields: []core.Node{
			kit.Field{Label: locales.Hosts(cx), Invalid: func() bool { hosts := o.hosts.Entered(); return len(hosts) > maxOriginHosts || wrong(hosts) }, Rule: locales.OriginHosts(cx),
				Control: o.hosts.Input(ui.TagInput{Placeholder: "*.example.com", Label: locales.Hosts(cx), TestID: "origin-hosts", Style: full, RemoveLabel: func(h string) string { return locales.Remove(cx, h) }})},
			kit.Field{Label: locales.PrivateKey(cx), Control: ui.Select[string]{Options: keys, Value: o.key.Get, OnChange: o.key.Set, Label: locales.PrivateKey(cx), Style: full, TestID: "origin-key"}},
			kit.Field{Label: locales.ValidFor(cx), Control: ui.Select[int]{Options: days, Value: o.days.Get, OnChange: o.days.Set, Label: locales.ValidFor(cx), Style: full, TestID: "origin-days"}},
		},
		Submit: func() func(ctx context.Context) error {
			hosts, key, days := core.Untracked(cx, o.hosts.Get), o.key.GetUntracked(), o.days.GetUntracked()
			return func(ctx context.Context) error {
				// Closing the form does not cut this off: Cloudflare may have signed the certificate by then, whose key would be lost.
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signingWait)
				defer cancel()
				certificate, private, err := o.client.CreateOriginCertificate(ctx, hosts, key, days)
				if err == nil {
					made <- madeKey{fileOf(certificate), certificate.PEM, private}
				}
				return err
			}
		},
		Done: func() {
			o.made.add(<-made)
			o.list.Refetch()
		}}
}
