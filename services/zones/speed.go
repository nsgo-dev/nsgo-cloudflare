package zones

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Speed is a zone's page of protocols and network settings. It fills what holds it.
type Speed struct {
	Session *session.Session
	ZoneID  string
	// Back, when set, puts a back button before the title.
	Back func()
}

// Render implements core.Node.
func (v Speed) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		s := newSettings(cx, NewClient(v.Session), v.ZoneID, Brotli, HTTP3, ZeroRTT, EarlyHints, WebSockets, IPv6)
		return s.page(cx, locales.Speed(cx), "speed", v.Back, nil, func(cx *core.Scope) []core.Node {
			return []core.Node{
				ui.FormSection{Title: locales.Compression(cx), Children: []core.Node{s.toggle(locales.Brotli(cx), Brotli)}},
				ui.FormSection{Title: locales.Protocols(cx), Children: []core.Node{
					s.toggle(locales.Http3(cx), HTTP3), s.toggle(locales.ZeroRtt(cx), ZeroRTT), s.toggle(locales.EarlyHints(cx), EarlyHints),
				}},
				ui.FormSection{Title: locales.Network(cx), Children: []core.Node{
					s.toggle(locales.WebSockets(cx), WebSockets), s.toggle(locales.Ipv6(cx), IPv6),
				}},
			}
		})
	})
}
