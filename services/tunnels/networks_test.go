package tunnels_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// leads are what the tunnel's private routes lead to, in the client's order.
func leads(t *testing.T, c *tunnels.Client, id string) []string {
	t.Helper()
	list, err := c.PrivateRoutes(t.Context(), cftest.AccountID, id)
	if err != nil {
		t.Fatal(err)
	}
	var all []string
	for _, r := range list {
		text := r.Network + r.Hostname
		if r.VirtualNetwork != "" && r.VirtualNetwork != "default" {
			text += " in " + r.VirtualNetwork
		}
		if r.Exact {
			text += " alone"
		}
		all = append(all, text)
	}
	return all
}

func TestPrivateRoutes(t *testing.T) {
	c := tunnels.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	office, lab := find(t, c, "office-gateway").ID, find(t, c, "home-lab").ID
	if got, want := leads(t, c, office), []string{"10.20.0.0/16", "10.20.0.0/16 in staging", "2001:db8:20::/48", "corp.example.net", "db.example.net alone"}; !slices.Equal(got, want) {
		t.Fatalf("routes = %q, want %q", got, want)
	}
	made, err := c.AddPrivateRoute(ctx, cftest.AccountID, lab, tunnels.PrivateRoute{Network: "192.168.1.0/24", Comment: "Home"})
	if err != nil || made.ID == "" || made.VirtualNetworkID == "" || made.Created.IsZero() {
		t.Fatalf("AddPrivateRoute = %+v, %v", made, err)
	}
	named, err := c.AddPrivateRoute(ctx, cftest.AccountID, lab, tunnels.PrivateRoute{Hostname: "nas.example.net", Exact: true})
	if err != nil || !named.Exact {
		t.Fatalf("AddPrivateRoute = %+v, %v", named, err)
	}
	if _, err := c.AddPrivateRoute(ctx, cftest.AccountID, lab, tunnels.PrivateRoute{Hostname: "lab.example.net"}); err != nil {
		t.Fatal(err)
	}
	next := made
	next.Network, next.Comment = "192.168.0.0/16", ""
	if err := c.ChangePrivateRoute(ctx, cftest.AccountID, made, next); err != nil {
		t.Fatal(err)
	}
	wide := named
	wide.Exact = false
	if err := c.ChangePrivateRoute(ctx, cftest.AccountID, named, wide); err != nil {
		t.Fatal(err)
	}
	if got, want := leads(t, c, lab), []string{"192.168.0.0/16", "lab.example.net", "nas.example.net"}; !slices.Equal(got, want) {
		t.Fatalf("routes = %q, want %q", got, want)
	}
	for _, r := range []tunnels.PrivateRoute{next, wide} {
		if err := c.DeletePrivateRoute(ctx, cftest.AccountID, r); err != nil {
			t.Fatal(err)
		}
		if err := c.DeletePrivateRoute(ctx, cftest.AccountID, r); err != nil {
			t.Fatalf("deleting a route again = %v", err)
		}
	}
	if got := leads(t, c, lab); !slices.Equal(got, []string{"lab.example.net"}) {
		t.Fatalf("routes = %q", got)
	}
	for _, r := range []tunnels.PrivateRoute{{Network: "10.20.0.0/16"}, {Network: "100.100.0.0/16"}, {Hostname: "corp.example.net"}} {
		if _, err := c.AddPrivateRoute(ctx, cftest.AccountID, lab, r); session.Message(err) == "" {
			t.Errorf("a route to %s is taken: %v", r.Network+r.Hostname, err)
		}
	}
}

func TestVirtualNetworks(t *testing.T) {
	c := tunnels.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	names := func() (all []string) {
		t.Helper()
		list, err := c.VirtualNetworks(ctx, cftest.AccountID)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range list {
			name := n.Name
			if n.Default {
				name += "*"
			}
			all = append(all, name)
		}
		return all
	}
	made, err := c.AddVirtualNetwork(ctx, cftest.AccountID, tunnels.VirtualNetwork{Name: "Branch", Comment: "Second office"})
	if err != nil || made.ID == "" || made.Default || made.Comment != "Second office" {
		t.Fatalf("AddVirtualNetwork = %+v, %v", made, err)
	}
	if got := names(); !slices.Equal(got, []string{"default*", "Branch", "staging"}) {
		t.Fatalf("networks = %q", got)
	}
	next := made
	next.Name, next.Default = "branch", true
	if err := c.ChangeVirtualNetwork(ctx, cftest.AccountID, made, next); err != nil {
		t.Fatal(err)
	}
	if got := names(); !slices.Equal(got, []string{"branch*", "default", "staging"}) {
		t.Fatalf("networks = %q", got)
	}
	if err := c.DeleteVirtualNetwork(ctx, cftest.AccountID, made.ID); session.Message(err) == "" {
		t.Fatalf("deleting the default network = %v", err)
	}
	// New routes go to the default network.
	route, err := c.AddPrivateRoute(ctx, cftest.AccountID, find(t, c, "home-lab").ID, tunnels.PrivateRoute{Network: "10.20.0.0/16"})
	if err != nil || route.VirtualNetworkID != made.ID {
		t.Fatalf("AddPrivateRoute = %+v, %v", route, err)
	}
}

// openRoutes shows the private routes of the tunnel called name.
func openRoutes(app *nsgotest.App, name string) {
	app.WaitFor("text:"+name, 5*time.Second)
	app.Press("text:" + name)
	app.WaitFor("id:tab-private", 5*time.Second)
	app.Press("id:tab-private")
}

func TestAddRoute(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:home-lab", 5*time.Second)
	app.Press("text:home-lab")
	app.WaitFor("id:tab-private", 5*time.Second)
	if sent(s, "GET /accounts/"+cftest.AccountID+"/teamnet") {
		t.Fatal("private routes load before their tab opens")
	}
	app.Press("id:tab-private")
	app.WaitFor("id:no-routes", 5*time.Second)
	app.Press("id:add-route")
	app.WaitFor("id:route-virtual", 5*time.Second)
	app.Type("id:route-network", "192.168")
	app.WaitFor("text:/such as 10.20.0.0/", 5*time.Second)
	if app.Enabled("id:route-form-submit") {
		t.Fatal("a part of an address is taken for a network")
	}
	// The bits of a host go, as does what a Chinese input method makes of the signs.
	app.Clear("id:route-network")
	app.Type("id:route-network", "192.168.1.7／24")
	app.Type("id:route-comment", "Home")
	app.Press("id:route-form-submit")
	app.WaitFor("text:192.168.1.0/24", 5*time.Second)
	app.WaitForGone("id:route-form", 5*time.Second)
	app.Find("text:default")

	app.Press("id:add-route")
	app.Press("id:route-to-hostname")
	app.WaitFor("id:route-hostname", 5*time.Second)
	for _, name := range []string{"10.0.0.1", "https://nas.example.net/files", "a b"} {
		app.Type("id:route-hostname", name)
		if app.Enabled("id:route-form-submit") {
			t.Errorf("%q is taken for a hostname", name)
		}
		app.Clear("id:route-hostname")
	}
	app.Type("id:route-hostname", "NAS.example.net")
	app.Press("id:route-form-submit")
	app.WaitFor("text:nas.example.net", 5*time.Second)
	app.Find("text:and subdomains")
}

func TestEditRoute(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	office := find(t, c, "office-gateway").ID
	app := start(t, s, 900)
	openRoutes(app, "office-gateway")
	app.WaitFor("text:2001:db8:20::/48", 5*time.Second)
	app.Press("text:2001:db8:20::/48")
	app.WaitFor("id:route-virtual", 5*time.Second)
	if app.Exists("id:route-kind") {
		t.Fatal("a route to a network can become one to a hostname")
	}
	if app.Enabled("id:route-form-submit") {
		t.Fatal("a route is saved unchanged")
	}
	app.Press("id:route-virtual")
	app.WaitFor("role:option >> text:staging", 5*time.Second)
	app.Press("role:option >> text:staging")
	app.Press("id:route-form-submit")
	app.WaitForGone("id:route-form", 5*time.Second)
	app.WaitUntil(5*time.Second, func() bool { return slices.Contains(leads(t, c, office), "2001:db8:20::/48 in staging") })

	app.Press("text:db.example.net")
	app.WaitFor("id:route-subdomains", 5*time.Second)
	app.Press("id:route-subdomains")
	app.Press("id:route-form-submit")
	app.WaitForGone("id:route-form", 5*time.Second)
	if got := leads(t, c, office); !slices.Contains(got, "db.example.net") {
		t.Fatalf("routes = %q", got)
	}
}

// TestRouteRefused has a new route clash with one that is there: the dialog says so and keeps what was typed.
func TestRouteRefused(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	openRoutes(app, "home-lab")
	app.WaitFor("id:no-routes", 5*time.Second)
	app.Press("id:add-route")
	app.WaitFor("id:route-virtual", 5*time.Second)
	app.Type("id:route-network", "10.20.0.0/16")
	app.Press("id:route-form-submit")
	app.WaitFor("text:/exact IP subnet/", 5*time.Second)
	if got := app.Find("id:route-network").Text; got != "10.20.0.0/16" {
		t.Fatalf("the network is now %q", got)
	}
}

// TestRouteWithoutNetworks adds a route while the virtual networks do not load, which goes to the default one.
func TestRouteWithoutNetworks(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/teamnet/virtual_networks", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	c := tunnels.NewClient(s.Session())
	app := start(t, s, 900)
	openRoutes(app, "home-lab")
	app.WaitFor("id:no-routes", 5*time.Second)
	app.Press("id:add-route")
	app.WaitFor("id:route-no-networks", 5*time.Second)
	app.Type("id:route-network", "192.168.1.1")
	app.Press("id:route-form-submit")
	app.WaitFor("text:192.168.1.1/32", 5*time.Second)
	if got := leads(t, c, find(t, c, "home-lab").ID); !slices.Equal(got, []string{"192.168.1.1/32"}) {
		t.Fatalf("routes = %q", got)
	}
}

// TestDeleteRoute deletes a route of a tunnel configured by a file: its private routes are Cloudflare's to keep all the same.
func TestDeleteRoute(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	openRoutes(app, "legacy-vpn")
	app.WaitFor("text:192.168.40.0/24", 5*time.Second)
	if label := app.Find("id:route >> role:button >> nth=0").Props.Label; !strings.HasPrefix(label, "192.168.40.0/24") || !strings.Contains(label, "Warehouse") {
		t.Errorf("the row reads %q", label)
	}
	app.Press("label:More for 192.168.40.0/24")
	app.Press("id:route-remove")
	app.WaitFor("text:Delete 192.168.40.0/24?", 5*time.Second)
	app.Find("text:/through legacy-vpn/")
	app.Press("id:confirm-action")
	app.WaitFor("id:no-routes", 5*time.Second)
}

// TestSameNetwork tells apart the routes to the same addresses in two virtual networks, before one of them is deleted.
func TestSameNetwork(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	app := start(t, s, 900)
	openRoutes(app, "office-gateway")
	app.WaitFor("text:corp.example.net", wait)
	app.Find("label:More for 10.20.0.0/16 (default)")
	app.Press("label:More for 10.20.0.0/16 (staging)")
	app.Press("id:route-remove")
	app.WaitFor("text:Delete 10.20.0.0/16 (staging)?", wait)
	app.Press("id:confirm-action")
	app.WaitFor("label:More for 10.20.0.0/16", wait)
	if got := leads(t, c, find(t, c, "office-gateway").ID); !slices.Contains(got, "10.20.0.0/16") || slices.Contains(got, "10.20.0.0/16 in staging") {
		t.Errorf("routes = %q", got)
	}
}

// TestWildcardRoute takes the wildcards Cloudflare does, which a route made elsewhere may have too.
func TestWildcardRoute(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "home-lab").ID
	if _, err := c.AddPrivateRoute(t.Context(), cftest.AccountID, id, tunnels.PrivateRoute{Hostname: "db.*.example.net"}); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	openRoutes(app, "home-lab")
	app.WaitFor("text:db.*.example.net", wait)
	app.Press("text:db.*.example.net")
	app.WaitFor("id:route-comment", wait)
	app.Type("id:route-comment", "Databases")
	app.Press("id:route-form-submit")
	app.WaitForGone("id:route-form", wait)
	app.WaitFor("text:Databases", wait)
	app.Press("id:add-route")
	app.Press("id:route-to-hostname")
	app.WaitFor("id:route-hostname", wait)
	for name, want := range map[string]bool{"*.lab.example.net": true, "*.*.example.net": false, "*-dev.example.net": false, "*": false} {
		app.Clear("id:route-hostname")
		app.Type("id:route-hostname", name)
		if got := app.Enabled("id:route-form-submit"); got != want {
			t.Errorf("%q can be saved: %v", name, got)
		}
	}
	app.Clear("id:route-hostname")
	app.Type("id:route-hostname", "*.lab.example.net")
	app.Press("id:route-subdomains")
	if app.Enabled("id:route-form-submit") {
		t.Error("a hostname alone may have a wildcard")
	}
}

func TestVirtualPage(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("label:Virtual networks")
	app.WaitFor("text:staging", 5*time.Second)
	app.Press("id:add-virtual")
	app.WaitFor("id:virtual-form", 5*time.Second)
	app.Type("id:virtual-name", "staging")
	app.Press("id:virtual-form-submit")
	app.WaitFor("text:/already have a virtual network/", 5*time.Second)
	app.Clear("id:virtual-name")
	app.Type("id:virtual-name", "branch")
	app.Press("id:virtual-default")
	app.Press("id:virtual-form-submit")
	app.WaitForGone("id:virtual-form", 5*time.Second)
	app.WaitFor("text:branch", 5*time.Second)
	if n := len(app.Query("text:Default")); n != 1 {
		t.Fatalf("%d networks are the default", n)
	}
	app.Press("text:branch")
	app.WaitFor("id:virtual-form", 5*time.Second)
	if app.Exists("id:virtual-default") {
		t.Fatal("the default network can stop being it")
	}
	app.Press("id:virtual-form-cancel")
	app.WaitForGone("id:virtual-form", 5*time.Second)

	app.Press("label:More for staging")
	app.Press("id:virtual-remove")
	app.WaitFor("text:Delete staging?", 5*time.Second)
	app.Press("id:confirm-action")
	app.WaitFor("text:/used by IP routes/", 5*time.Second)
	app.Press("id:confirm-cancel")
	app.WaitForGone("text:Delete staging?", 5*time.Second)
	app.Press("text:default")
	app.WaitFor("id:virtual-form", 5*time.Second)
	app.Find("label:Name")
	app.Find("label:Comment")
	app.Find("label:Make it the default")
}

// TestPhoneRoutes keeps the tabs, the routes and their dialog inside a narrow window.
func TestPhoneRoutes(t *testing.T) {
	app := start(t, cftest.Demo(), 360, nsgotest.Size(360, 560))
	inside := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if f := app.Find(id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 || f.Origin.Y+f.Size.Height > 560 {
				t.Errorf("%s stands at %v, past a window of 360 by 560 points", id, f)
			}
		}
	}
	openRoutes(app, "office-gateway")
	app.WaitFor("text:corp.example.net", 5*time.Second)
	app.Advance(time.Second)
	inside("id:tab-private", "id:add-route", "label:More for corp.example.net")
	app.Screenshot("phone-private-routes")
	app.Press("text:2001:db8:20::/48")
	app.WaitFor("id:route-virtual", 5*time.Second)
	app.Advance(time.Second)
	inside("id:route-network", "id:route-virtual", "id:route-comment", "id:route-delete", "id:route-form-submit")
	app.Screenshot("phone-private-route")
	app.Press("id:route-form-cancel")
	app.Advance(time.Second)
	app.Press("id:tab-connectors")
	app.WaitFor("text:fra13", 5*time.Second)
	app.Advance(time.Second)
	inside("id:tab-connectors")
	app.Press("label:Back")
	app.WaitFor("id:virtual-networks", 5*time.Second)
	app.Advance(time.Second)
	inside("id:virtual-networks", "id:add")
	app.Press("id:virtual-networks")
	app.WaitFor("text:staging", 5*time.Second)
	app.Advance(time.Second)
	inside("id:add-virtual", "label:More for staging")
	app.Screenshot("phone-virtual-networks")
	app.Press("text:staging")
	app.WaitFor("id:virtual-default", 5*time.Second)
	app.Advance(time.Second)
	inside("id:virtual-default", "id:virtual-delete", "id:virtual-form-submit")
	app.Screenshot("phone-virtual-network")
}

// TestLookRoutes saves how the private routes and virtual networks look; only a run on a platform draws.
func TestLookRoutes(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	openRoutes(app, "office-gateway")
	app.WaitFor("text:corp.example.net", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("private-routes")
	app.Press("id:add-route")
	app.WaitFor("id:route-virtual", 5*time.Second)
	app.Type("id:route-network", "10.30.0.0/16")
	app.Advance(time.Second)
	app.Screenshot("private-route")
	app.Press("id:route-to-hostname")
	app.WaitFor("id:route-hostname", 5*time.Second)
	app.Type("id:route-hostname", "wiki.example.net")
	app.Advance(time.Second)
	app.Screenshot("private-hostname")
	app.Press("id:route-form-cancel")
	app.Advance(time.Second)
	app.Press("label:Back")
	app.WaitFor("id:virtual-networks", 5*time.Second)
	app.Advance(time.Second)
	app.Press("id:virtual-networks")
	app.WaitFor("text:staging", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("virtual-networks")
	app.Press("text:staging")
	app.WaitFor("id:virtual-form", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("virtual-network")
}

func TestLookRoutesDark(t *testing.T) {
	app := start(t, cftest.Demo(), 900, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "zh-CN", Dark: true}))
	openRoutes(app, "office-gateway")
	app.WaitFor("text:corp.example.net", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("dark-private-routes")
}
