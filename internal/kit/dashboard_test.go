package kit_test

import (
	"testing"

	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

func TestPlace(t *testing.T) {
	for _, c := range []struct{ got, want string }{
		{kit.DashR2.In("acc"), "https://dash.cloudflare.com/acc/r2/overview"},
		{kit.DashBucket.In("acc", "eu", "my-bucket"), "https://dash.cloudflare.com/acc/r2/eu/buckets/my-bucket"},
		{kit.DashDNS.In("acc", "example.com"), "https://dash.cloudflare.com/acc/example.com/dns/records"},
		{kit.DashApps.In("acc"), "https://one.dash.cloudflare.com/acc/access/apps"},
		{kit.DashZeroTrust.In("acc"), "https://one.dash.cloudflare.com/acc/"},
		{kit.DashMyTokens.In(""), "https://dash.cloudflare.com/profile/api-tokens"},
		// Without an account the dashboard asks which one.
		{kit.DashDNS.In("", "example.com"), "https://dash.cloudflare.com/?to=/:account/example.com/dns/records"},
		{kit.DashWorkflow.In("acc", "a/b?c"), "https://dash.cloudflare.com/acc/workers/workflows/a%2Fb%3Fc"},
		{kit.DashDNS.In("acc", ""), ""},
	} {
		if c.got != c.want {
			t.Errorf("got %q, want %q", c.got, c.want)
		}
	}
}

func TestDashboardMenu(t *testing.T) {
	address := kit.DashD1.In("acc")
	app := start(t, func(cx *core.Scope) core.Node { return kit.DashboardMenu(cx, address) })
	app.Press("label:More")
	app.Press("role:menuitem Open in dashboard")
	if len(app.OpenedURLs) != 1 || app.OpenedURLs[0] != address {
		t.Fatalf("opened %v", app.OpenedURLs)
	}
	if start(t, func(cx *core.Scope) core.Node { return kit.DashboardMenu(cx, "") }).Exists("role:button") {
		t.Fatal("a menu shows without a place to go")
	}
}
