package notifications

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/notifications/locales"
)

// webhookForm is the dialog that adds a webhook, and the one that shows and renames shown.
type webhookForm struct {
	open, editing         *core.Signal[bool]
	name, address, secret *core.Signal[string]
	shown                 *core.Signal[Webhook]
}

func newWebhookForm(cx *core.Scope) webhookForm {
	f := webhookForm{open: core.NewSignal(cx, false), editing: core.NewSignal(cx, false), name: core.NewSignal(cx, ""), address: core.NewSignal(cx, ""), secret: core.NewSignal(cx, ""), shown: core.NewSignal(cx, Webhook{})}
	cx.Effect(func() {
		// A secret does not outlive its dialog.
		if !f.open.Get() {
			f.secret.Set("")
		}
	})
	return f
}

// ask opens the dialog that adds a webhook.
func (f *webhookForm) ask() {
	f.name.Set("")
	f.address.Set("")
	f.open.Set(true)
}

// kindText is what the service at a webhook's address is called.
func kindText(cx *core.Scope, kind string) string {
	switch kind {
	case "datadog":
		return "Datadog"
	case "discord":
		return "Discord"
	case "feishu":
		return "Feishu"
	case "gchat":
		return "Google Chat"
	case "opsgenie":
		return "OpsGenie"
	case "slack":
		return "Slack"
	case "splunk":
		return "Splunk"
	case "generic":
		return locales.Generic(cx)
	}
	return plain(kind)
}

// stateText is how the last message to w went, empty when there was none.
func stateText(cx *core.Scope, w Webhook) string {
	switch {
	case w.Failing():
		return locales.Failing(cx)
	case w.LastSuccess.IsZero():
		return ""
	}
	return locales.Delivering(cx)
}

func (p *page) webhooksView(cx *core.Scope) core.Node {
	return kit.Async[[]Webhook]{Resource: p.webhooks, IsEmpty: func(l []Webhook) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Webhook, Title: locales.NoWebhooks(cx), TestID: "no-webhooks"},
		Then: func(cx *core.Scope, get func() []Webhook) core.Node {
			shown := func() []Webhook {
				q := p.query.Get()
				var list []Webhook
				for _, w := range get() {
					if kit.Matches(q, w.Name, w.URL, kindText(cx, w.Kind)) {
						list = append(list, w)
					}
				}
				return list
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.FilterWebhooks(cx))),
				kit.Table[Webhook]{TestID: "webhook", Label: locales.Webhooks(cx), Rows: shown, Key: func(w Webhook) string { return w.ID }, Empty: noMatch(cx),
					OnOpen: func(w Webhook) {
						p.webhook.shown.Set(w)
						p.webhook.name.Set(w.Name)
						p.webhook.editing.Set(true)
					},
					Columns: []kit.Column[Webhook]{
						{Title: locales.Name(cx), Flex: 2, Text: func(w Webhook) string { return w.Name }},
						{Title: locales.Service(cx), Width: 110, Text: func(w Webhook) string { return kindText(cx, w.Kind) }},
						{Title: locales.Address(cx), Flex: 3, Mono: true, Text: func(w Webhook) string { return w.URL }},
						{Title: locales.State(cx), Width: 100, Trailing: true, Text: func(w Webhook) string { return stateText(cx, w) }, Cell: func(cx *core.Scope, row func() Webhook) core.Node {
							return core.Show{When: func() bool { return stateText(cx, row()) != "" }, Then: func(cx *core.Scope) core.Node {
								// In a view of its own the badge stands in the middle of its row.
								return core.View{Style: core.Style{FlexShrink: core.NoShrink}, Children: []core.Node{ui.Badge{TextFunc: func() string { return stateText(cx, row()) }, VariantFunc: func() ui.BadgeVariant {
									if row().Failing() {
										return ui.BadgeDanger
									}
									return ui.BadgeSuccess
								}}}}
							}}
						}},
					}})
		}}
}

// validAddress reports whether text can be a webhook's address.
func validAddress(text string) bool {
	u, err := url.Parse(text)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Hostname() != "" && !strings.ContainsAny(text, " \t")
}

func (p *page) addWebhook(cx *core.Scope) core.Node {
	f := &p.webhook
	name, address := func() string { return strings.TrimSpace(f.name.Get()) }, func() string { return strings.TrimSpace(f.address.Get()) }
	where := kit.TextField(locales.Address(cx), f.address, ui.Input{Placeholder: "https://example.com/alerts", KeyboardType: core.KeyboardURL, TestID: "webhook-address"})
	where.Invalid, where.Rule = func() bool { return len(address()) > len("https://") && !validAddress(address()) }, locales.BadUrl(cx)
	return kit.Form{Open: f.open, Title: locales.AddWebhook(cx), Action: locales.AddWebhook(cx), TestID: "webhook-form", Reload: p.webhooks.Refetch,
		Fields: []core.Node{
			kit.TextField(locales.Name(cx), f.name, ui.Input{AutoFocus: true, TestID: "webhook-name"}),
			where,
			kit.TextField(locales.Optional(cx, locales.Secret(cx)), f.secret, ui.Input{Masked: true, AutoComplete: core.AutoCompleteOff, TestID: "webhook-secret"}),
			core.Text{Content: locales.SendsTest(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		},
		Valid: func() bool { return name() != "" && validAddress(address()) },
		Submit: func() func(ctx context.Context) error {
			name, address, secret := core.Untracked(cx, name), core.Untracked(cx, address), f.secret.GetUntracked()
			return func(ctx context.Context) error {
				_, err := p.client.AddWebhook(ctx, p.AccountID, name, address, secret)
				return err
			}
		},
		Done: func() {
			kit.Notify(p.cx, locales.WebhookAdded(p.cx))
			p.webhooks.Refetch()
		}}
}

// editWebhook shows a webhook. Cloudflare changes nothing but its name.
func (p *page) editWebhook(cx *core.Scope) core.Node {
	f := &p.webhook
	w := f.shown.Get()
	rows := []core.Node{ui.FormRow{Title: locales.Service(cx), Value: func() string { return kindText(cx, w.Kind) }}, ui.FormRow{Title: locales.Address(cx), Value: func() string { return w.URL }}}
	at := func(title string, t time.Time) {
		if !t.IsZero() {
			rows = append(rows, ui.FormRow{Title: title, Value: func() string { return kit.Time(cx, t) }})
		}
	}
	at(locales.Created(cx), w.Created)
	at(locales.LastSuccess(cx), w.LastSuccess)
	at(locales.LastFailure(cx), w.LastFailure)
	name := func() string { return strings.TrimSpace(f.name.Get()) }
	return kit.Form{Open: f.editing, Title: locales.Webhook(cx), TestID: "webhook-info", Reload: p.webhooks.Refetch,
		Fields: []core.Node{kit.TextField(locales.Name(cx), f.name, ui.Input{TestID: "webhook-rename"}), ui.FormSection{Children: rows}},
		Valid:  func() bool { return name() != "" && name() != w.Name },
		Submit: func() func(ctx context.Context) error {
			name := core.Untracked(cx, name)
			return func(ctx context.Context) error { return p.client.RenameWebhook(ctx, p.AccountID, w.ID, name) }
		},
		Done: func() {
			kit.Notify(p.cx, locales.WebhookSaved(p.cx))
			p.webhooks.Refetch()
		},
		Danger: ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "webhook-delete", OnPress: func() {
			f.editing.Set(false)
			p.confirm.Ask(locales.DeleteWebhookTitle(p.cx, w.Name), locales.DeleteWebhookText(p.cx), kit.DeleteLabel(p.cx), func(ctx context.Context) error { return p.client.DeleteWebhook(ctx, p.AccountID, w.ID) }, func() {
				kit.Notify(p.cx, locales.WebhookDeleted(p.cx))
				p.webhooks.Refetch()
				p.policies.Refetch()
			})
		}}}
}

func (p *page) pagerDutyView(cx *core.Scope) core.Node {
	none := func(cx *core.Scope) core.Node {
		return kit.Async[map[string]bool]{Resource: p.eligible, Then: func(cx *core.Scope, get func() map[string]bool) core.Node {
			return core.Dynamic(func(cx *core.Scope) core.Node {
				if may, known := get()[ByPagerDuty]; known && !may {
					return kit.Blank{Icon: lucide.Siren, Title: locales.PagerDutyPlan(cx), TestID: "pagerduty-plan"}
				}
				// It takes a consent at PagerDuty that only the dashboard asks for.
				return kit.Blank{Icon: lucide.Siren, Title: locales.NoPagerDuty(cx), TestID: "no-pagerduty", Action: ui.Button{Text: locales.Connect(cx), Icon: lucide.ExternalLink, Variant: ui.ButtonSecondary, TestID: "connect",
					OnPress: func() { cx.OpenURL(kit.DashNotifications.In(p.AccountID), nil) }}}
			})
		}}
	}
	return kit.Async[[]Service]{Resource: p.services, Then: func(cx *core.Scope, get func() []Service) core.Node {
		return core.Show{When: func() bool { return len(get()) > 0 }, Else: none, Then: func(cx *core.Scope) core.Node {
			return kit.Table[Service]{TestID: "service", Label: locales.PagerDuty(cx), Rows: get, Key: func(s Service) string { return s.ID }, Columns: []kit.Column[Service]{
				{Title: locales.Service(cx), Flex: 1, Text: func(s Service) string { return s.Name }},
				{Title: locales.Id(cx), Flex: 1, Mono: true, Text: func(s Service) string { return s.ID }},
			}}
		}}
	}}
}

// disconnect asks to remove every PagerDuty service: Cloudflare removes no single one.
func (p *page) disconnect() {
	p.confirm.Ask(locales.DisconnectTitle(p.cx), locales.DisconnectText(p.cx), locales.Disconnect(p.cx), func(ctx context.Context) error { return p.client.DisconnectPagerDuty(ctx, p.AccountID) }, func() {
		kit.Notify(p.cx, locales.Disconnected(p.cx))
		p.services.Refetch()
		p.policies.Refetch()
	})
}
