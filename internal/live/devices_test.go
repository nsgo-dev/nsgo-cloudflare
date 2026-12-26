package live

import (
	"context"
	"testing"

	"github.com/nsgo-dev/nsgo-cloudflare/services/devices"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func init() { reads["devices"] = readDevices }

func readDevices(t *testing.T, ctx context.Context, s *session.Session, account string) {
	c := devices.NewClient(s)
	page := report(t, "devices", func(p devices.Page) int { return len(p.Devices) })(c.Devices(ctx, account, devices.Query{}, ""))
	for _, d := range first(page.Devices) {
		report[devices.Device](t, "device", nil)(c.Device(ctx, account, d.ID))
		report(t, "registrations", many[devices.Registration])(c.Registrations(ctx, account, d.ID))
	}
	for _, p := range first(report(t, "profiles", many[devices.Profile])(c.Profiles(ctx, account))) {
		report(t, "split tunnels", func(s devices.Split) int { return len(s.Routes) })(c.Split(ctx, account, p.ID))
		report(t, "local domains", many[devices.Local])(c.Locals(ctx, account, p.ID))
	}
}
