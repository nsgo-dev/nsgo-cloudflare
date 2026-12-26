package dns

import (
	"context"
	"strconv"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// settings is a page of the view: how Cloudflare answers for the zone as a whole. The name servers and the SOA record are there to read.
func (p *page) settings(cx *core.Scope, back func()) kit.Page {
	now := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Settings, error) {
		return p.client.Settings(ctx, p.ZoneID)
	})
	task, confirm := kit.NewTask(cx), kit.NewConfirm(cx)
	// done shows the change that work made.
	done := func(change func(*Settings)) func() {
		return func() {
			s, _ := now.Get()
			change(&s)
			kit.Settle(cx, now, s)
		}
	}
	body := func(cx *core.Scope, get func() Settings) core.Node {
		flatten := ui.FormRow{Title: locales.FlattenAll(cx), DetailFunc: func() string {
			if p.Free && !get().FlattenAll {
				return locales.PaidPlan(cx)
			}
			return locales.FlattenAllDetail(cx)
		}, Control: ui.Switch{Label: locales.FlattenAll(cx), Checked: func() bool { return get().FlattenAll }, TestID: "flatten-all", Disabled: func() bool { return task.Busy() || p.Free && !get().FlattenAll }, OnChange: func(on bool) {
			task.Run(func(ctx context.Context) error { return p.client.SetFlattenAll(ctx, p.ZoneID, on) }, done(func(s *Settings) { s.FlattenAll = on }))
		}}}
		several := ui.FormRow{Title: locales.MultiProvider(cx), Detail: locales.MultiProviderDetail(cx), Control: ui.Switch{Label: locales.MultiProvider(cx), Checked: func() bool { return get().MultiProvider }, TestID: "multi-provider", Disabled: task.Busy, OnChange: func(on bool) {
			work, after := func(ctx context.Context) error { return p.client.SetMultiProvider(ctx, p.ZoneID, on) }, done(func(s *Settings) { s.MultiProvider = on })
			if on {
				task.Run(work, after)
				return
			}
			// The domain's answers lose the other providers' name servers at once.
			confirm.Ask(locales.MultiProviderTitle(cx), locales.MultiProviderText(cx), locales.TurnOff(cx), work, after)
		}}}
		value := func(title string, text func(Settings) string) core.Node {
			return ui.FormRow{Title: title, Value: func() string { return text(get()) }}
		}
		seconds := func(title string, of func(SOA) int) core.Node {
			return value(title, func(s Settings) string { return locales.Seconds(cx, of(s.SOA)) })
		}
		return kit.Scroll(
			ui.FormSection{TestID: "answers", Children: []core.Node{flatten, several}},
			ui.FormSection{Title: locales.Servers(cx), TestID: "servers", Children: []core.Node{
				value(locales.Type(cx), func(s Settings) string { return serversText(cx, s) }),
				value(locales.Ttl(cx), func(s Settings) string { return locales.Seconds(cx, s.ServersTTL) }),
				value(locales.ZoneMode(cx), func(s Settings) string { return modeText(cx, s.Mode) }),
			}},
			ui.FormSection{Title: locales.SoaRecord(cx), TestID: "soa", Children: []core.Node{
				value(locales.SoaPrimary(cx), func(s Settings) string {
					if s.SOA.Primary == "" {
						return locales.Automatic(cx)
					}
					return s.SOA.Primary
				}),
				value(locales.SoaAdmin(cx), func(s Settings) string { return s.SOA.Admin }),
				seconds(locales.SoaRefresh(cx), func(s SOA) int { return s.Refresh }),
				seconds(locales.SoaRetry(cx), func(s SOA) int { return s.Retry }),
				seconds(locales.SoaExpire(cx), func(s SOA) int { return s.Expire }),
				seconds(locales.SoaMissing(cx), func(s SOA) int { return s.Missing }),
				seconds(locales.Ttl(cx), func(s SOA) int { return s.TTL }),
			}},
			kit.DashboardButton(cx, kit.DashDNSSettings.In(p.AccountID, p.ZoneName)),
		)
	}
	return kit.Page{Title: locales.Settings(cx), TestID: "settings", Back: back, Actions: []core.Node{kit.Refresh(cx, func() bool { return now.Loading() || task.Busy() }, now.Refetch)},
		Body: core.Group{confirm, kit.Async[Settings]{Resource: now, Then: body}}}
}

// serversText says whose the zone's name servers are.
func serversText(cx *core.Scope, s Settings) string {
	text := s.Servers
	switch s.Servers {
	case ServersStandard:
		return locales.ServersStandard(cx)
	case ServersAdvanced:
		return locales.ServersAdvanced(cx)
	case ServersAccount, ServersSet:
		text = locales.ServersAccount(cx)
	case ServersTenant:
		text = locales.ServersTenant(cx)
	case ServersZone:
		return locales.ServersZone(cx)
	}
	if s.ServerSet > 0 {
		text += " · " + locales.ServersSet(cx, strconv.Itoa(s.ServerSet))
	}
	return text
}

func modeText(cx *core.Scope, mode string) string {
	switch mode {
	case ModeStandard:
		return locales.ModeStandard(cx)
	case ModeCDNOnly:
		return locales.ModeCdnOnly(cx)
	case ModeDNSOnly:
		return locales.ModeDnsOnly(cx)
	}
	return mode
}
