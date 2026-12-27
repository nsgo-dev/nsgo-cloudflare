package zones

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"
	"github.com/nsgo-dev/nsgo/ui/editor"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

const (
	// maxOriginHosts is the most hosts an origin certificate has.
	maxOriginHosts = 200
	// expiresSoon is how long before its end a certificate says so: Cloudflare sends no word of it.
	expiresSoon = 30 * day
	// keyExpiry is how long a copied private key stays on the clipboard.
	keyExpiry = 5 * time.Minute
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
	// made are those just made, each shown with its key until the user is done with it: closing the form and sending it again makes two.
	made *core.Signal[[]originPair]
}

// originPair is a new certificate and the key to it, which nothing else holds.
type originPair struct {
	certificate OriginCertificate
	key         string
}

func newOrigins(cx *core.Scope, client *Client, zoneID, zoneName string, confirm *kit.Confirm) *origins {
	o := &origins{cx: cx, client: client, zoneName: zoneName, confirm: confirm, creating: core.NewSignal(cx, false), hosts: kit.NewTags(cx, nil, cleanHosts), key: core.NewSignal(cx, KeyRSA), days: core.NewSignal(cx, 0),
		open: core.NewSignal(cx, false), shown: core.NewSignalFunc(cx, OriginCertificate{}, nil), made: core.NewSignalFunc[[]originPair](cx, nil, nil)}
	o.list = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]OriginCertificate, error) {
		return client.OriginCertificates(ctx, zoneID)
	})
	// The key on screen is the only copy there is.
	kit.Hold(cx, func() bool { return len(o.made.Get()) > 0 })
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

// expiry is the badge of a certificate that ends soon or has ended, empty for the others.
func expiry(cx *core.Scope, c OriginCertificate) (string, ui.BadgeVariant) {
	switch left := time.Until(c.Expires); {
	case c.Expires.IsZero() || left > expiresSoon:
		return "", ui.BadgeNeutral
	case left > 0:
		return kit.FromNow(cx, c.Expires), ui.BadgeWarn
	}
	return locales.CertExpired(cx), ui.BadgeDanger
}

func (o *origins) section(cx *core.Scope) core.Node {
	row := func(cx *core.Scope, item func() OriginCertificate, _ func() int) core.Node {
		badge := func() string { text, _ := expiry(cx, item()); return text }
		return kit.Row(ui.FormRow{TitleFunc: func() string { return strings.Join(item().Hosts, ", ") }, TitleMaxLines: 1,
			DetailFunc: func() string {
				c := item()
				if c.Expires.IsZero() {
					return keyText(c.Key)
				}
				return locales.TypeUntil(cx, keyText(c.Key), date(cx, c.Expires))
			},
			Control: core.Show{When: func() bool { return badge() != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.Badge{TextFunc: badge, VariantFunc: func() ui.BadgeVariant { _, v := expiry(cx, item()); return v }}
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
	return core.Group{o.form(cx), o.pair(cx), core.Dynamic(func(cx *core.Scope) core.Node { return o.info(cx, o.shown.Get()) })}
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
		sections = append(sections, o.text(cx, locales.Certificate(cx), "origin-pem", c, ".pem", func() string { return c.PEM }, kit.CopyButton(cx, locales.Certificate(cx), func() string { return c.PEM })))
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

// text is what goes in a file on the server, with its buttons to copy and to save it, the second named after the certificate's first host with ext at its end.
func (o *origins) text(cx *core.Scope, title, testID string, c OriginCertificate, ext string, text func() string, copy core.Node) core.Node {
	save := func() {
		name := "origin"
		if len(c.Hosts) > 0 {
			name = strings.TrimPrefix(c.Hosts[0], "*.")
		}
		o.cx.SaveFile(core.SaveOptions{Name: kit.FileName(name, "origin") + ext, MIME: "application/x-pem-file", Data: []byte(core.Untracked(cx, text))}, func(_ bool, _ string, err error) { kit.Fail(o.cx, err) })
	}
	return core.VStack(core.Style{Gap: 4},
		core.HStack(core.Style{Gap: 4, Padding: core.Edges{Left: 12}},
			core.Text{Content: title, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})}, core.Spacer(), copy,
			ui.IconButton{Icon: lucide.Download, Label: locales.SaveNamed(cx, title), OnPress: save, TestID: "save-" + testID}),
		core.View{Style: core.Style{Background: ui.ColorInset, CornerRadius: ui.RadiusCard, Padding: core.Symmetric(10, 8)}, Children: []core.Node{
			editor.Editor{Value: text, ReadOnly: true, SoftWrap: true, NoLineNumbers: true, NoFolding: true, NoActiveLine: true, NoIndentGuides: true, MinRows: 6, MaxRows: 6, ScrollBeyondLastLine: -1, Label: title, TestID: testID},
		}})
}

func (o *origins) form(cx *core.Scope) core.Node {
	// Two requests may go at once, whose certificates must not swap keys.
	made := make(chan originPair, 8)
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
					made <- originPair{certificate, private}
				}
				return err
			}
		},
		Done: func() {
			o.made.Set(append(slices.Clone(o.made.GetUntracked()), <-made))
			o.list.Refetch()
		}}
}

// pair is the dialog with a new certificate and its key. Only its button closes it, for a stray Escape would lose the key for good.
func (o *origins) pair(cx *core.Scope) core.Node {
	open := func() bool { return len(o.made.Get()) > 0 }
	kit.Covers(cx, open)
	return ui.Dialog{Open: open, OnOpenChange: func(bool, base.Reason) {}, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, NoGrabber: true, TestID: "origin-made", StyleFunc: kit.DialogWidth(cx, pemWidth),
		Title: locales.OriginCertificate(cx), Description: locales.KeyOnce(cx),
		Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
			all := o.made.Get()
			if len(all) == 0 {
				return core.Group{}
			}
			made := all[0]
			certificate, key := func() string { return made.certificate.PEM }, func() string { return made.key }
			return core.VStack(core.Style{Gap: 14},
				o.text(cx, locales.Certificate(cx), "made-certificate", made.certificate, ".pem", certificate, kit.CopyButton(cx, locales.Certificate(cx), certificate)),
				o.text(cx, locales.PrivateKey(cx), "made-key", made.certificate, ".key", key, ui.IconButton{Icon: lucide.Copy, Label: locales.CopyKey(cx), TestID: "copy-key", OnPress: func() {
					o.cx.SetClipboard(made.key, core.ClipboardOptions{Sensitive: true, Expire: keyExpiry})
					kit.Notify(o.cx, locales.KeyCopied(o.cx))
				}}))
		})},
		Footer: []core.Node{ui.Button{Text: locales.KeySaved(cx), TestID: "origin-done", OnPress: func() {
			if all := o.made.GetUntracked(); len(all) > 0 {
				o.made.Set(slices.Clone(all[1:]))
			}
		}}}}
}
