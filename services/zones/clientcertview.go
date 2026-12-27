package zones

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
)

// maxClientName is the room for a name in a certificate's subject.
const maxClientName = 64

// clientCertificates are the certificates by which devices show who they are to the website, and the hosts that ask for one, with the dialogs that make, show, revoke and restore a certificate.
type clientCertificates struct {
	cx               *core.Scope
	client           *Client
	zoneID, zoneName string
	list             *core.Resource[[]ClientCertificate]
	asking           *core.Resource[[]string]
	confirm          *kit.Confirm
	// What the form that makes one holds.
	creating  *core.Signal[bool]
	name, key *core.Signal[string]
	days      *core.Signal[int]
	made      *madeKeys
	open      *core.Signal[bool]
	shown     *core.Signal[ClientCertificate]
	restoring *kit.Task
	// The dialog of the hosts that ask began with those of before.
	editing *core.Signal[bool]
	hosts   *kit.Tags
	before  []string
}

func newClientCertificates(cx *core.Scope, client *Client, zoneID, zoneName string, confirm *kit.Confirm) *clientCertificates {
	c := &clientCertificates{cx: cx, client: client, zoneID: zoneID, zoneName: zoneName, confirm: confirm, creating: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), key: core.NewSignal(cx, KeyRSA), days: core.NewSignal(cx, 0),
		made: newMadeKeys(cx, "client"), open: core.NewSignal(cx, false), shown: core.NewSignalFunc(cx, ClientCertificate{}, nil), restoring: kit.NewTask(cx), editing: core.NewSignal(cx, false), hosts: kit.NewTags(cx, nil, cleanHosts)}
	c.restoring.Follow(c.open)
	c.list = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]ClientCertificate, error) {
		return client.ClientCertificates(ctx, zoneID)
	})
	c.asking = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]string, error) {
		return client.ClientHosts(ctx, zoneID)
	})
	return c
}

func (c *clientCertificates) refetch() {
	c.list.Refetch()
	c.asking.Refetch()
}

// clientState is what a certificate's badge says, empty for one that is good for some time to come.
func clientState(cx *core.Scope, one ClientCertificate) (string, ui.BadgeVariant) {
	switch one.Status {
	case ClientRevoked, "pending_revocation":
		return locales.ClientRevoked(cx), ui.BadgeNeutral
	case "pending_reactivation":
		return locales.CertPending(cx), ui.BadgeAccent
	}
	return expiry(cx, one.Expires)
}

func (c *clientCertificates) section(cx *core.Scope) core.Node {
	row := func(cx *core.Scope, item func() ClientCertificate, _ func() int) core.Node {
		badge := func() string { text, _ := clientState(cx, item()); return text }
		return kit.Row(ui.FormRow{TitleFunc: func() string { return clientName(cx, item()) }, TitleMaxLines: 1,
			DetailFunc: func() string {
				if item().Expires.IsZero() {
					return ""
				}
				return locales.ValidUntil(cx, date(cx, item().Expires))
			},
			Control: core.Show{When: func() bool { return badge() != "" }, Then: func(cx *core.Scope) core.Node {
				return ui.Badge{TextFunc: badge, VariantFunc: func() ui.BadgeVariant { _, v := clientState(cx, item()); return v }}
			}},
			OnPress: func() { c.shown.Set(item()); c.open.Set(true) }, TestID: "client-" + item().ID}, badge)
	}
	return ui.FormSection{Title: locales.ClientCertificates(cx), TestID: "client-certificates", Footer: locales.ClientFooter(cx), Children: []core.Node{
		kit.Row(ui.FormRow{Title: locales.ClientHosts(cx), TestID: "client-hosts", OnPress: c.editHosts, Disabled: func() bool { _, ok := c.asking.Get(); return !ok || c.asking.Err() != nil }, DetailFunc: func() string {
			if err := c.asking.Err(); err != nil {
				return kit.Explain(cx, err)
			}
			hosts, ok := c.asking.Get()
			if ok && len(hosts) == 0 {
				return locales.ClientNoHosts(cx)
			}
			return strings.Join(hosts, ", ")
		}}),
		kit.Async[[]ClientCertificate]{Resource: c.list, Then: func(_ *core.Scope, get func() []ClientCertificate) core.Node {
			return core.Each(get, func(one ClientCertificate) string { return one.ID }, row)
		}}.Render(cx),
		ui.FormRow{Title: locales.CreateClient(cx), Variant: ui.FormRowAccent, TestID: "create-client", OnPress: func() {
			c.name.Set("")
			c.key.Set(KeyRSA)
			c.days.Set(slices.Max(ClientValidities))
			c.creating.Set(true)
		}},
	}}
}

// clientName is whose a certificate is, or its serial number where its subject does not say.
func clientName(cx *core.Scope, one ClientCertificate) string {
	switch {
	case one.Name != "":
		return one.Name
	case one.Serial != "":
		return one.Serial
	}
	return locales.ClientCertificate(cx)
}

func (c *clientCertificates) dialogs(cx *core.Scope) core.Node {
	return core.Group{c.form(cx), c.hostsForm(cx), c.made.dialog(cx, locales.ClientCertificate(cx), locales.ClientKeyOnce(cx)), core.Dynamic(func(cx *core.Scope) core.Node { return c.info(cx, c.shown.Get()) })}
}

// info shows the certificate one, and revokes it, or restores it when it is revoked.
func (c *clientCertificates) info(cx *core.Scope, one ClientCertificate) core.Node {
	fact := func(title, text string) core.Node {
		return ui.FormRow{Title: title, Value: func() string { return text }}
	}
	facts := []core.Node{}
	if text, variant := clientState(cx, one); text != "" {
		facts = append(facts, ui.FormRow{Title: locales.Status(cx), Control: ui.Badge{Text: text, Variant: variant, TestID: "client-state"}})
	}
	if !one.Issued.IsZero() {
		facts = append(facts, fact(locales.Issued(cx), date(cx, one.Issued)))
	}
	if !one.Expires.IsZero() {
		facts = append(facts, fact(locales.Expires(cx), date(cx, one.Expires)))
	}
	if one.Serial != "" {
		facts = append(facts, ui.FormRow{Title: locales.Serial(cx), Detail: one.Serial, DetailStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, Control: kit.CopyButton(cx, locales.Serial(cx), func() string { return one.Serial })})
	}
	sections := []core.Node{ui.FormSection{Children: facts}}
	if one.PEM != "" {
		sections = append(sections, pemText(cx, c.cx, locales.Certificate(cx), "client-pem", kit.FileName(one.Name, "client")+".pem", func() string { return one.PEM }, kit.CopyButton(cx, locales.Certificate(cx), func() string { return one.PEM })))
	}
	info := kit.Info{Open: c.open, Title: clientName(cx, one), Width: pemWidth, TestID: "client", Children: sections}
	if one.Status == ClientRevoked {
		info.Children = append(info.Children, ui.Button{Text: locales.Restore(cx), Variant: ui.ButtonSecondary, Busy: c.restoring.Busy, TestID: "restore-client", OnPress: func() {
			c.restoring.Run(func(ctx context.Context) error { return c.client.RestoreClientCertificate(ctx, c.zoneID, one.ID) }, func() {
				c.open.Set(false)
				kit.Notify(c.cx, locales.Restored(c.cx))
				c.list.Refetch()
			})
		}})
		return info
	}
	info.Danger = ui.Button{Text: locales.Revoke(cx), Variant: ui.ButtonDanger, TestID: "revoke-client", OnPress: func() {
		c.open.Set(false)
		c.confirm.Ask(locales.RevokeTitle(c.cx, clientName(c.cx, one)), locales.RevokeClientText(c.cx), locales.RevokeShort(c.cx), func(ctx context.Context) error { return c.client.RevokeClientCertificate(ctx, c.zoneID, one.ID) }, func() {
			kit.Notify(c.cx, locales.Revoked(c.cx))
			c.list.Refetch()
		})
	}}
	return info
}

func (c *clientCertificates) form(cx *core.Scope) core.Node {
	// Two requests may go at once, whose certificates must not swap keys.
	made := make(chan madeKey, 8)
	full := core.Style{Width: core.Pct(100)}
	keys := []ui.Option[string]{{Value: KeyRSA, Label: "RSA 2048"}, {Value: KeyECDSA, Label: "ECDSA P-256"}}
	days := make([]ui.Option[int], len(ClientValidities))
	for i, d := range ClientValidities {
		days[i] = ui.Option[int]{Value: d, Label: kit.Length(cx, time.Duration(d)*day)}
	}
	name := func() string { return strings.TrimSpace(c.name.Get()) }
	return kit.Form{Open: c.creating, Title: locales.CreateClient(cx), Action: locales.CreateShort(cx), TestID: "client-form", Reload: c.list.Refetch,
		Valid: func() bool { n := len([]rune(name())); return n > 0 && n <= maxClientName },
		Fields: []core.Node{
			kit.TextField(locales.ClientName(cx), c.name, ui.Input{Placeholder: locales.ClientNameHint(cx), AutoFocus: true, MaxLength: maxClientName, TestID: "client-name"}),
			kit.Field{Label: locales.PrivateKey(cx), Control: ui.Select[string]{Options: keys, Value: c.key.Get, OnChange: c.key.Set, Label: locales.PrivateKey(cx), Style: full, TestID: "client-key"}},
			kit.Field{Label: locales.ValidFor(cx), Control: ui.Select[int]{Options: days, Value: c.days.Get, OnChange: c.days.Set, Label: locales.ValidFor(cx), Style: full, TestID: "client-days"}},
		},
		Submit: func() func(ctx context.Context) error {
			name, key, days := core.Untracked(cx, name), c.key.GetUntracked(), c.days.GetUntracked()
			return func(ctx context.Context) error {
				// Closing the form does not cut this off: Cloudflare may have signed the certificate by then, whose key would be lost.
				ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), signingWait)
				defer cancel()
				certificate, private, err := c.client.CreateClientCertificate(ctx, c.zoneID, name, key, days)
				if err == nil {
					made <- madeKey{kit.FileName(name, "client"), certificate.PEM, private}
				}
				return err
			}
		},
		Done: func() {
			c.made.add(<-made)
			c.list.Refetch()
		}}
}

func (c *clientCertificates) editHosts() {
	c.before = core.Untracked(c.cx, func() []string { hosts, _ := c.asking.Get(); return hosts })
	c.hosts.Set(slices.Clone(c.before))
	c.editing.Set(true)
}

// sameHosts reports whether a and b are the same hosts, whose order means nothing.
func sameHosts(a, b []string) bool {
	return len(a) == len(b) && !slices.ContainsFunc(a, func(h string) bool { return !slices.Contains(b, h) })
}

// hostsForm edits the hosts that ask for a certificate, which are saved as one list.
func (c *clientCertificates) hostsForm(cx *core.Scope) core.Node {
	// A certificate of the zone is of no use to a host of another one. What Cloudflare already has is not judged.
	wrong := func(h string) bool {
		zone := input.Host(c.zoneName)
		return !slices.Contains(c.before, h) && (!input.IsDomain(h) || zone != "" && h != zone && !strings.HasSuffix(h, "."+zone))
	}
	var saved []string
	return kit.Form{Open: c.editing, Title: locales.ClientHosts(cx), TestID: "client-hosts-form", Reload: c.asking.Refetch,
		Valid: func() bool { return !slices.ContainsFunc(c.hosts.Get(), wrong) && !sameHosts(c.hosts.Get(), c.before) },
		Fields: []core.Node{kit.Field{Label: locales.Hosts(cx), Rule: locales.ClientHostsRule(cx), Invalid: func() bool { return slices.ContainsFunc(c.hosts.Entered(), wrong) },
			Control: c.hosts.Input(ui.TagInput{Placeholder: "api." + exampleHost(c.zoneName), Label: locales.Hosts(cx), TestID: "client-hosts-tags", Style: core.Style{Width: core.Pct(100)}, RemoveLabel: func(h string) string { return locales.Remove(cx, h) }})}},
		Submit: func() func(ctx context.Context) error {
			next, before, changed := core.Untracked(cx, c.hosts.Get), c.before, errors.New(locales.ClientHostsChanged(c.cx))
			return func(ctx context.Context) (err error) {
				saved, err = c.client.SetClientHosts(ctx, c.zoneID, func(now []string) ([]string, error) {
					if !sameHosts(now, before) {
						return nil, changed
					}
					return next, nil
				})
				return err
			}
		},
		Done: func() {
			kit.Settle(c.cx, c.asking, saved)
			kit.Notify(c.cx, locales.ClientHostsSaved(c.cx))
		}}
}

func exampleHost(zone string) string {
	if zone == "" {
		return "example.com"
	}
	return zone
}
