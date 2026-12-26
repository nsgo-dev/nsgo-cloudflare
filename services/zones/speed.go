package zones

import (
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Speed is a zone's page of what Cloudflare does to pages and images, of protocols and of network settings. It fills what holds it.
type Speed struct {
	Session *session.Session
	ZoneID  string
	// ZoneName and AccountID are for the way to Cloudflare's dashboard: without a name there is none, and without an account the dashboard asks for it.
	ZoneName, AccountID string
	// Back, when set, puts a back button before the title.
	Back func()
}

// Render implements core.Node.
func (v Speed) Render(cx *core.Scope) core.Node {
	return kit.Root(cx, func(cx *core.Scope) core.Node {
		s := newSettings(cx, NewClient(v.Session), v.ZoneID, RocketLoader, SpeedBrain, CloudflareFonts, Brotli, Polish, WebP, AVIF, HTTP2, HTTP2Priorities, OriginHTTPVersion, HTTP3, ZeroRTT, EarlyHints, WebSockets, IPv6, PseudoIPv4, IPGeolocation, OnionRouting, PlatformOptimization)
		return s.page(cx, locales.Speed(cx), "speed", kit.DashSpeed.In(v.AccountID, v.ZoneName), v.Back, nil, func(cx *core.Scope) []core.Node {
			return []core.Node{
				ui.FormSection{Title: locales.SpeedPages(cx), Children: []core.Node{
					s.toggle("Rocket Loader", RocketLoader), s.toggle("Speed Brain", SpeedBrain), s.toggle("Cloudflare Fonts", CloudflareFonts),
				}},
				s.apo(cx),
				ui.FormSection{Title: locales.Images(cx), Children: []core.Node{
					s.choice("Polish", Polish, []ui.Option[string]{{Value: Off, Label: locales.PolishOff(cx)}, {Value: "lossless", Label: locales.Lossless(cx)}, {Value: "lossy", Label: locales.Lossy(cx)}}),
					// Only Polish answers in these.
					core.Show{When: func() bool { v := s.value(Polish); return v != "" && v != Off }, Then: func(cx *core.Scope) core.Node {
						return core.Group{s.toggle(locales.ToWebp(cx), WebP), s.toggle(locales.ToAvif(cx), AVIF)}
					}},
				}},
				ui.FormSection{Title: locales.Compression(cx), Children: []core.Node{s.toggle(locales.Brotli(cx), Brotli)}},
				ui.FormSection{Title: locales.Protocols(cx), Children: []core.Node{
					s.toggle("HTTP/2", HTTP2), s.toggle(locales.Http2Priorities(cx), HTTP2Priorities), s.originHTTP2(cx),
					s.toggle(locales.Http3(cx), HTTP3), s.toggle(locales.ZeroRtt(cx), ZeroRTT), s.toggle(locales.EarlyHints(cx), EarlyHints),
				}},
				ui.FormSection{Title: locales.Network(cx), Children: []core.Node{
					s.toggle(locales.WebSockets(cx), WebSockets), s.toggle(locales.Ipv6(cx), IPv6),
					s.choice("Pseudo IPv4", PseudoIPv4, []ui.Option[string]{{Value: Off, Label: locales.PseudoOff(cx)}, {Value: "add_header", Label: locales.PseudoAdd(cx)}, {Value: "overwrite_header", Label: locales.PseudoOverwrite(cx)}}),
					s.toggle(locales.IpGeolocation(cx), IPGeolocation), s.toggle(locales.OnionRouting(cx), OnionRouting),
				}},
			}
		})
	})
}

// originHTTP2 is a switch over OriginHTTPVersion, which has only two versions to choose from.
func (s *settings) originHTTP2(cx *core.Scope) core.Node {
	return s.switchRow(locales.OriginHttp2(cx), OriginHTTPVersion, func() bool { return s.value(OriginHTTPVersion) == "2" }, func(on bool) {
		if on {
			s.change(OriginHTTPVersion, "2")
		} else {
			s.change(OriginHTTPVersion, "1")
		}
	})
}
