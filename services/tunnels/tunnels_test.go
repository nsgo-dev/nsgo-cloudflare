package tunnels_test

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	_ "github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/patient"
	"github.com/nsgo-dev/nsgo-cloudflare/services/tunnels"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func start(t *testing.T, s *cftest.Server, width core.Points, options ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	options = append([]nsgotest.Option{nsgotest.Size(width, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"})}, options...)
	return nsgotest.Start(t, func(*core.Scope) core.Node { return tunnels.View{Session: s.Session(), AccountID: cftest.AccountID} }, options...)
}

func sent(s *cftest.Server, prefix string) bool {
	return slices.ContainsFunc(s.Requests(), func(r string) bool { return strings.HasPrefix(r, prefix) })
}

// find returns the demo's tunnel called name.
func find(t *testing.T, c *tunnels.Client, name string) tunnels.Tunnel {
	t.Helper()
	list, err := c.List(t.Context(), cftest.AccountID)
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(t tunnels.Tunnel) bool { return t.Name == name })
	if i < 0 {
		t.Fatalf("no tunnel %q in %+v", name, list)
	}
	return list[i]
}

func TestClient(t *testing.T) {
	c := tunnels.NewClient(cftest.Demo().Session())
	ctx := t.Context()
	made, err := c.Create(ctx, cftest.AccountID, "new")
	if err != nil || made.ID == "" || !made.Remote || made.Status != tunnels.Inactive {
		t.Fatalf("Create = %+v, %v", made, err)
	}
	if err := c.Rename(ctx, cftest.AccountID, made.ID, "newer"); err != nil {
		t.Fatal(err)
	}
	if got, err := c.Get(ctx, cftest.AccountID, made.ID); err != nil || got.Name != "newer" {
		t.Fatalf("Get = %+v, %v", got, err)
	}
	before, err := c.Token(ctx, cftest.AccountID, made.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.RotateToken(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatal(err)
	}
	if after, err := c.Token(ctx, cftest.AccountID, made.ID); err != nil || after == before {
		t.Fatalf("RotateToken kept the token, %v", err)
	}
	if err := c.Delete(ctx, cftest.AccountID, made.ID); err != nil {
		t.Fatal(err)
	}
	office := find(t, c, "office-gateway")
	connectors, err := c.Connectors(ctx, cftest.AccountID, office.ID)
	if err != nil || len(connectors) != 2 || len(connectors[0].Connections) != 4 || connectors[0].Connections[0].DataCenter != "fra08" {
		t.Fatalf("Connectors = %+v, %v", connectors, err)
	}
	if err := c.Delete(ctx, cftest.AccountID, office.ID); err == nil {
		t.Fatal("a tunnel with connections was deleted")
	}
	if err := c.Disconnect(ctx, cftest.AccountID, office.ID); err != nil {
		t.Fatal(err)
	}
	if err := c.Delete(ctx, cftest.AccountID, office.ID); err != nil {
		t.Fatal(err)
	}
}

// TestConfigure keeps the order, the catch-all and every setting a Host does not show.
func TestConfigure(t *testing.T) {
	s := cftest.Demo()
	var put string
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	config, err := c.Config(t.Context(), cftest.AccountID, id)
	if err != nil || len(config.Hosts) != 4 || config.CatchAll != tunnels.NotFound {
		t.Fatalf("Config = %+v, %v", config, err)
	}
	if got := config.Hosts[1].Settings(); len(got) != 1 || got[0] != (tunnels.Setting{Name: "noTLSVerify", Value: "true"}) {
		t.Fatalf("Settings = %+v", got)
	}
	changed, err := c.Configure(t.Context(), cftest.AccountID, id, func(c *tunnels.Config) error {
		c.Hosts[0].Service = "http://localhost:9090"
		c.Hosts[1].Path = ""
		c.Hosts = append(c.Hosts, tunnels.Host{Hostname: "new.example.com", Service: "http://localhost:1"})
		return nil
	})
	if err != nil || len(changed.Hosts) != 5 || changed.Version != config.Version+1 {
		t.Fatalf("Configure = %+v, %v", changed, err)
	}
	s.Handle("PUT /accounts/{account}/cfd_tunnel/{tunnel}/configurations", func(r *cftest.Request) cftest.Response {
		put = string(r.Body)
		return cftest.Result(map[string]any{"version": 9})
	})
	if _, err := c.Configure(t.Context(), cftest.AccountID, id, func(*tunnels.Config) error { return nil }); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"httpHostHeader":"app.internal"`, `"keepAliveTimeout":90`, `"warp-routing":{"enabled":false}`, `"noTLSVerify":true`, `{"service":"http_status:404"}]`, `"service":"http://localhost:9090"`} {
		if !strings.Contains(put, want) {
			t.Errorf("the saved configuration lacks %s: %s", want, put)
		}
	}
	if strings.Contains(put, `"path"`) {
		t.Errorf("an emptied path is still sent: %s", put)
	}
}

func TestZoneOf(t *testing.T) {
	list := []tunnels.Zone{{ID: "1", Name: "example.com"}, {ID: "2", Name: "dev.example.com"}}
	for hostname, want := range map[string]string{"example.com": "1", "a.example.com": "1", "a.dev.example.com": "2", "*.dev.example.com": "2", "a.example.com.": "1", "A。Example。com": "1", "notexample.com": "", "": ""} {
		if z, ok := tunnels.ZoneOf(list, hostname); z.ID != want || ok != (want != "") {
			t.Errorf("ZoneOf(%q) = %+v, %v", hostname, z, ok)
		}
	}
}

// TestRoute makes a record once, however often it is asked for.
func TestRoute(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	for range 2 {
		if err := c.Route(t.Context(), cftest.ZoneID, "new.example.com", "some-tunnel"); err != nil {
			t.Fatal(err)
		}
	}
	made := 0
	for _, r := range s.Requests() {
		if strings.HasPrefix(r, "POST /zones/"+cftest.ZoneID+"/dns_records") {
			made++
		}
	}
	if made != 1 {
		t.Fatalf("%d records were made", made)
	}
}

func TestCreate(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("id:add")
	if app.Enabled("id:create-form-submit") {
		t.Fatal("a tunnel without a name can be created")
	}
	app.Type("id:create-name", "warehouse")
	app.Press("id:create-form-submit")
	app.WaitFor("id:install-command", 5*time.Second)
	if got := app.Find("id:install-command").Text; !strings.HasPrefix(got, "sudo cloudflared service install ey") {
		t.Fatalf("the command is %q", got)
	}
	app.Press("text:Docker")
	app.WaitFor("text:/docker run cloudflare/", 5*time.Second)
	app.Press("id:install-done")
	app.WaitForGone("id:install-command", 5*time.Second)
	app.WaitFor("id:no-hostnames", 5*time.Second)
}

// TestCreateRefused keeps the dialog with Cloudflare's reason.
func TestCreateRefused(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("id:add")
	app.Type("id:create-name", "staging")
	app.Press("id:create-form-submit")
	app.WaitFor("text:/already have a tunnel/", 5*time.Second)
}

func TestSearch(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Type("id:search", "lab")
	app.WaitForGone("text:office-gateway", 5*time.Second)
	app.Find("text:home-lab")
	app.Type("id:search", "none of them")
	app.WaitFor("id:no-match", 5*time.Second)
}

// TestAddHostname adds a hostname under the others and its DNS record.
func TestAddHostname(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Press("id:add-hostname")
	app.Type("id:host-name", "shop.example.com")
	app.Type("id:host-address", "https://localhost:9443")
	app.WaitFor("id:host-dns", 5*time.Second)
	app.Press("id:host-form-submit")
	app.WaitForGone("id:host-form", 5*time.Second)
	app.WaitFor("id:hostname-shop.example.com >> text:https://localhost:9443", 5*time.Second)
	if !sent(s, "POST /zones/"+cftest.ZoneID+"/dns_records") {
		t.Fatalf("no DNS record was made: %v", s.Requests())
	}
	id := find(t, tunnels.NewClient(s.Session()), "office-gateway").ID
	config, err := tunnels.NewClient(s.Session()).Config(t.Context(), cftest.AccountID, id)
	if err != nil || config.Hosts[4].Hostname != "shop.example.com" || config.CatchAll != tunnels.NotFound {
		t.Fatalf("Config = %+v, %v", config, err)
	}
}

// TestPastedHostname takes a hostname as a browser or a DNS file has it, and a status as an input method writes it.
func TestPastedHostname(t *testing.T) {
	for typed, want := range map[string]string{"https://Shop.example.com/": "shop.example.com", "shop.example.com.": "shop.example.com", "bücher.example.com": "xn--bcher-kva.example.com"} {
		s := cftest.Demo()
		app := start(t, s, 900)
		app.WaitFor("text:office-gateway", 5*time.Second)
		app.Press("text:office-gateway")
		app.WaitFor("text:git.example.com", 5*time.Second)
		app.Press("id:add-hostname")
		app.Type("id:host-name", typed)
		app.Type("id:host-address", "https://localhost:9443")
		app.WaitFor("id:host-dns", 5*time.Second)
		if !app.Enabled("id:host-form-submit") {
			t.Errorf("%q cannot be saved", typed)
			continue
		}
		app.Press("id:host-form-submit")
		app.WaitForGone("id:host-form", 5*time.Second)
		if !app.Exists("id:hostname-" + want) {
			t.Errorf("%q is not saved as %s", typed, want)
		}
	}
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Press("id:add-hostname")
	app.Type("id:host-address", "http://localhost:80")
	for _, typed := range []string{"shop.example.com/admin", "shop.example.com／admin", "https://shop.example.com/admin"} {
		app.Clear("id:host-name")
		app.Type("id:host-name", typed)
		if app.Enabled("id:host-form-submit") {
			t.Errorf("%q can be saved without its path", typed)
		}
	}
}

// TestOrigin changes how the connector speaks to a host, over what holds for the whole configuration, and leaves the settings Origin does not have.
func TestOrigin(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	config, err := c.Config(t.Context(), cftest.AccountID, id)
	if err != nil || config.Hosts[0].Origin != (tunnels.Origin{HostHeader: "app.internal"}) || config.Hosts[1].Origin != (tunnels.Origin{NoTLSVerify: true}) {
		t.Fatalf("Config = %+v, %v", config, err)
	}
	var put string
	s.Handle("GET /accounts/{account}/cfd_tunnel/{tunnel}/configurations", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"version":3,"config":{"originRequest":{"noTLSVerify":true,"originServerName":"origin.example.com"},"ingress":[
			{"hostname":"a.example.com","service":"https://localhost:1","originRequest":{"connectTimeout":10}},
			{"hostname":"b.example.com","service":"https://localhost:2"},
			{"hostname":"c.example.com","service":"https://localhost:3","originRequest":null},
			{"service":"http_status:404"}]}}}`))
	})
	s.Handle("PUT /accounts/{account}/cfd_tunnel/{tunnel}/configurations", func(r *cftest.Request) cftest.Response {
		put = string(r.Body)
		return cftest.Result(map[string]any{"version": 4})
	})
	if _, err := c.Configure(t.Context(), cftest.AccountID, id, func(c *tunnels.Config) error {
		if want := (tunnels.Origin{NoTLSVerify: true, ServerName: "origin.example.com"}); c.Hosts[0].Origin != want || c.Hosts[1].Origin != want {
			t.Errorf("the hosts do not have the configuration's settings: %+v", c.Hosts)
		}
		c.Hosts[0].Origin = tunnels.Origin{HostHeader: "a.internal"}
		c.Hosts[2].Origin.NoTLSVerify = false
		c.Hosts = append(c.Hosts, tunnels.Host{Hostname: "d.example.com", Service: "https://localhost:4"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"originRequest":{"connectTimeout":10,"httpHostHeader":"a.internal","noTLSVerify":false,"originServerName":""}`, `{"hostname":"b.example.com","service":"https://localhost:2"}`, `{"hostname":"d.example.com","service":"https://localhost:4"}`,
		`"originRequest":{"noTLSVerify":false}`, `{"service":"http_status:404"}`, `"originRequest":{"noTLSVerify":true,"originServerName":"origin.example.com"}`} {
		if !strings.Contains(put, want) {
			t.Errorf("the saved configuration lacks %s: %s", want, put)
		}
	}
}

// TestUnroute deletes only the record that leads to the tunnel.
func TestUnroute(t *testing.T) {
	c := tunnels.NewClient(cftest.Demo().Session())
	if err := c.Route(t.Context(), cftest.ZoneID, "new.example.com", "some-tunnel"); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[string]bool{"another-tunnel": false, "some-tunnel": true} {
		if got, err := c.Routed(t.Context(), cftest.ZoneID, "new.example.com", id); err != nil || got != want {
			t.Errorf("Routed to %s = %v, %v", id, got, err)
		}
	}
	for _, id := range []string{"another-tunnel", "some-tunnel", "some-tunnel"} {
		if err := c.Unroute(t.Context(), cftest.ZoneID, "new.example.com", id); err != nil {
			t.Fatal(err)
		}
		if got, err := c.Routed(t.Context(), cftest.ZoneID, "new.example.com", "some-tunnel"); err != nil || got != (id == "another-tunnel") {
			t.Errorf("after Unroute from %s the record is there: %v, %v", id, got, err)
		}
	}
}

// TestEditOrigin offers each setting where the service's scheme has it, and saves what was changed.
func TestEditOrigin(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:http://localhost:8080", 5*time.Second)
	app.Press("text:http://localhost:8080")
	app.WaitFor("id:host-header", 5*time.Second)
	if got := app.Find("id:host-header").Text; got != "app.internal" || app.Exists("id:host-no-verify") {
		t.Fatalf("over HTTP the Host header is %q, and TLS is offered: %v", got, app.Exists("id:host-no-verify"))
	}
	app.Find("id:host-settings >> text:connectTimeout")
	if app.Exists("text:httpHostHeader") {
		t.Error("a setting with a field shows among the others too")
	}
	app.Clear("id:host-address")
	app.Type("id:host-address", "https://localhost:8443")
	app.WaitFor("label:Disable TLS verification", 5*time.Second)
	app.Press("id:host-no-verify")
	app.Type("id:host-server-name", "Origin.Example.com")
	app.Clear("id:host-header")
	app.Type("id:host-header", "app internal")
	if app.Enabled("id:host-form-submit") {
		t.Error("a Host header with a space can be saved")
	}
	app.Clear("id:host-header")
	app.Type("id:host-header", "app.internal:8443")
	app.Press("id:host-form-submit")
	app.WaitForGone("id:host-form", 5*time.Second)
	c := tunnels.NewClient(s.Session())
	config, err := c.Config(t.Context(), cftest.AccountID, find(t, c, "office-gateway").ID)
	if want := (tunnels.Origin{NoTLSVerify: true, HostHeader: "app.internal:8443", ServerName: "origin.example.com"}); err != nil || config.Hosts[0].Origin != want {
		t.Fatalf("Origin = %+v, %v", config.Hosts[0].Origin, err)
	}
	if got := config.Hosts[0].Settings(); got[0] != (tunnels.Setting{Name: "connectTimeout", Value: "10"}) {
		t.Fatalf("Settings = %+v", got)
	}
}

// TestOriginDefaults starts a new hostname from the settings of the whole configuration, which the form then turns off for it alone, and leaves the catch-all without any.
func TestOriginDefaults(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "ci-runner").ID
	if err := s.Session().JSON(t.Context(), http.MethodPut, "accounts/"+cftest.AccountID+"/cfd_tunnel/"+id+"/configurations", nil, map[string]any{"config": map[string]any{
		"originRequest": map[string]any{"noTLSVerify": true}, "ingress": []any{map[string]any{"service": tunnels.NotFound}}}}, nil); err != nil {
		t.Fatal(err)
	}
	app := start(t, s, 900)
	app.WaitFor("text:ci-runner", wait)
	app.Press("text:ci-runner")
	app.WaitUntil(wait, func() bool { return app.Exists("id:add-hostname") && app.Enabled("id:add-hostname") })
	app.Press("id:add-hostname")
	app.Type("id:host-name", "ci.example.test")
	app.Type("id:host-address", "https://localhost:9443")
	app.WaitFor("id:host-no-verify", wait)
	app.Press("id:host-no-verify")
	app.Press("id:host-form-submit")
	app.WaitForGone("id:host-form", wait)
	config, err := c.Config(t.Context(), cftest.AccountID, id)
	if err != nil || len(config.Hosts) != 1 {
		t.Fatalf("Config = %+v, %v", config, err)
	}
	if h := config.Hosts[0]; h.Origin.NoTLSVerify || !slices.Equal(h.Settings(), []tunnels.Setting{{Name: "noTLSVerify", Value: "false"}}) {
		t.Errorf("the new hostname has %+v, %+v", h.Origin, h.Settings())
	}

	var put string
	s.Handle("GET /accounts/{account}/cfd_tunnel/{tunnel}/configurations", func(*cftest.Request) cftest.Response {
		return cftest.Raw("application/json", []byte(`{"success":true,"result":{"version":1,"config":{"originRequest":{"noTLSVerify":true}}}}`))
	})
	s.Handle("PUT /accounts/{account}/cfd_tunnel/{tunnel}/configurations", func(r *cftest.Request) cftest.Response {
		put = string(r.Body)
		return cftest.Result(map[string]any{"version": 2})
	})
	if _, err := c.Configure(t.Context(), cftest.AccountID, id, func(*tunnels.Config) error { return nil }); err != nil || !strings.Contains(put, `"ingress":[{"service":"http_status:404"}]`) {
		t.Errorf("a configuration without rules is saved as %s, %v", put, err)
	}
}

// TestOriginElsewhere saves the one setting that was changed over what was changed elsewhere since the page loaded, and nothing of a scheme that was picked for a moment.
func TestOriginElsewhere(t *testing.T) {
	const wait = 5 * time.Second
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", wait)
	app.Press("text:office-gateway")
	app.WaitFor("text:https://localhost:8443", wait)
	app.Press("text:https://localhost:8443")
	app.WaitFor("id:host-header", wait)
	if _, err := c.Configure(t.Context(), cftest.AccountID, id, func(c *tunnels.Config) error {
		c.Hosts[1].Origin.ServerName = "origin.example.com"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	app.Type("id:host-header", "api.internal")
	app.Press("id:host-form-submit")
	app.WaitForGone("id:host-form", wait)
	config, err := c.Config(t.Context(), cftest.AccountID, id)
	if want := (tunnels.Origin{NoTLSVerify: true, HostHeader: "api.internal", ServerName: "origin.example.com"}); err != nil || config.Hosts[1].Origin != want {
		t.Errorf("Origin = %+v, %v", config.Hosts[1].Origin, err)
	}

	app.Press("text:ssh://localhost:22")
	app.WaitFor("id:host-address", wait)
	app.Clear("id:host-address")
	app.Type("id:host-address", "https://localhost:22")
	app.WaitFor("id:host-no-verify", wait)
	app.Press("id:host-no-verify")
	app.Type("id:host-header", "not a host")
	app.Clear("id:host-address")
	app.Type("id:host-address", "ssh://localhost:2222")
	app.WaitForGone("id:host-no-verify", wait)
	if !app.Enabled("id:host-form-submit") {
		t.Fatal("a field that no longer shows keeps the form from being saved")
	}
	app.Press("id:host-form-submit")
	app.WaitForGone("id:host-form", wait)
	if config, err = c.Config(t.Context(), cftest.AccountID, id); err != nil || config.Hosts[2].Service != "ssh://localhost:2222" || config.Hosts[2].Origin != (tunnels.Origin{}) {
		t.Errorf("the host is %+v, %v", config.Hosts[2], err)
	}
}

// remove opens the dialog that deletes a hostname of office-gateway.
func remove(app *nsgotest.App, hostname string) {
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("id:hostname-"+hostname, 5*time.Second)
	app.Press("id:hostname-" + hostname + " >> id:hostname-menu")
	app.Press("id:hostname-delete")
	app.WaitFor("id:remove-action", 5*time.Second)
}

// TestRemoveRecord deletes a hostname's DNS record with it when asked to, and never offers it while another path of the hostname needs the record.
func TestRemoveRecord(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	for _, hostname := range []string{"git.example.com", "app.example.com"} {
		if err := c.Route(t.Context(), cftest.ZoneID, hostname, id); err != nil {
			t.Fatal(err)
		}
	}
	routed := func(hostname string) bool {
		found, err := c.Routed(t.Context(), cftest.ZoneID, hostname, id)
		if err != nil {
			t.Fatal(err)
		}
		return found
	}
	app := start(t, s, 900)
	remove(app, "app.example.com")
	app.Advance(time.Second)
	if app.Exists("id:remove-record") {
		t.Error("the record of a hostname with another path is offered")
	}
	app.Press("id:remove-cancel")
	app.WaitForGone("id:remove-dialog", 5*time.Second)
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	app.Press("id:hostname-delete")
	app.WaitFor("text:Delete its DNS record in example.com too", 5*time.Second)
	app.Press("id:remove-record")
	app.Press("id:remove-action")
	app.WaitForGone("id:hostname-git.example.com", 5*time.Second)
	if routed("git.example.com") || !routed("app.example.com") {
		t.Errorf("git has its record: %v, app: %v", routed("git.example.com"), routed("app.example.com"))
	}
}

// TestRecordKept says what became of the DNS record when it could not be read or not be deleted.
func TestRecordKept(t *testing.T) {
	refuse := func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	}
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	if err := c.Route(t.Context(), cftest.ZoneID, "git.example.com", find(t, c, "office-gateway").ID); err != nil {
		t.Fatal(err)
	}
	s.Handle("DELETE /zones/{zone}/dns_records/{record}", refuse)
	app := start(t, s, 900)
	remove(app, "git.example.com")
	app.WaitFor("id:remove-record", 5*time.Second)
	app.Press("id:remove-record")
	app.Press("id:remove-action")
	app.WaitForGone("id:hostname-git.example.com", 5*time.Second)
	app.WaitFor("text:/its DNS record stays/", 5*time.Second)

	s = cftest.Demo()
	s.Handle("GET /zones/{zone}/dns_records", refuse)
	app = start(t, s, 900)
	remove(app, "git.example.com")
	app.WaitFor("id:remove-unread", 5*time.Second)
	app.Press("id:remove-action")
	app.WaitForGone("id:hostname-git.example.com", 5*time.Second)
}

// TestRemoveLost loses the answer to a deletion: trying again takes the hostname as gone, and still deletes its DNS record.
func TestRemoveLost(t *testing.T) {
	const wait = 5 * time.Second
	demo := cftest.Demo()
	routed(t, demo)
	s := faulty.New(demo)
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return tunnels.View{Session: s.Session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700),
		nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	remove(app, "git.example.com")
	app.WaitFor("id:remove-record", wait)
	app.Press("id:remove-record")
	lost := s.Fail(faulty.At(http.MethodPut, "/configurations"), faulty.Lost)
	app.Press("id:remove-action")
	app.WaitFor("id:remove-error", wait)
	lost.Stop()
	app.Press("id:remove-action")
	app.WaitForGone("id:remove-dialog", wait)
	app.WaitForGone("id:hostname-git.example.com", wait)
	if found, err := c.Routed(t.Context(), cftest.ZoneID, "git.example.com", id); err != nil || found {
		t.Errorf("the DNS record is still there: %v, %v", found, err)
	}
}

// TestRemoveRefused keeps the dialog with Cloudflare's reason, and the DNS record with the hostname.
func TestRemoveRefused(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	if err := c.Route(t.Context(), cftest.ZoneID, "git.example.com", id); err != nil {
		t.Fatal(err)
	}
	s.Handle("PUT /accounts/{account}/cfd_tunnel/{tunnel}/configurations", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusBadRequest, 1056, "Bad Configuration: the origin is unknown")
	})
	app := start(t, s, 900)
	remove(app, "git.example.com")
	app.WaitFor("id:remove-record", 5*time.Second)
	app.Press("id:remove-record")
	app.Press("id:remove-action")
	app.WaitFor("text:/the origin is unknown/", 5*time.Second)
	if found, err := c.Routed(t.Context(), cftest.ZoneID, "git.example.com", id); err != nil || !found {
		t.Errorf("the record of a hostname that stays is gone: %v", err)
	}
}

// TestEditHostname leaves the DNS alone when the hostname stays, and keeps the settings the dialog only shows.
func TestEditHostname(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:https://localhost:8443", 5*time.Second)
	app.Press("text:https://localhost:8443")
	app.WaitFor("id:host-no-verify", 5*time.Second)
	app.Clear("id:host-address")
	if app.Enabled("id:host-form-submit") {
		t.Fatal("a hostname without a service can be saved")
	}
	app.Type("id:host-address", "localhost:8444")
	app.Press("id:host-form-submit")
	app.WaitFor("text:https://localhost:8444", 5*time.Second)
	if sent(s, "POST /zones/") {
		t.Fatal("a DNS record was made for a hostname that did not change")
	}
}

func TestOrderAndRemove(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	app.Press("id:hostname-up")
	c := tunnels.NewClient(s.Session())
	id := find(t, c, "office-gateway").ID
	hosts := func() []string {
		config, err := c.Config(t.Context(), cftest.AccountID, id)
		if err != nil {
			t.Fatal(err)
		}
		var names []string
		for _, h := range config.Hosts {
			names = append(names, h.Hostname+h.Path)
		}
		return names
	}
	app.WaitUntil(5*time.Second, func() bool { return hosts()[1] == "git.example.com" })
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	app.Press("id:hostname-delete")
	app.Press("id:remove-action")
	app.WaitForGone("text:git.example.com", 5*time.Second)
	if got := hosts(); len(got) != 3 || got[0] != "app.example.com" || got[1] != "app.example.com^/api/" {
		t.Fatalf("the hostnames are %v", got)
	}
}

func TestRotate(t *testing.T) {
	s := cftest.Demo()
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:2 connectors", 5*time.Second)
	app.Press("id:more")
	app.Press("id:rotate")
	app.Press("id:rotate-now")
	app.Press("id:rotate-form-submit")
	app.WaitFor("id:install-command", 5*time.Second)
	app.WaitFor("text:0 connectors", 5*time.Second)
	if !sent(s, "PATCH /accounts/") {
		t.Fatal("the token was not rotated")
	}
}

// gate holds the requests that hold matches until open closes, and answers the rest as the server does.
type gate struct {
	http.RoundTripper
	hold func(r *http.Request) bool
	open chan struct{}
}

func (g gate) RoundTrip(r *http.Request) (*http.Response, error) {
	if g.hold(r) {
		select {
		case <-g.open:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	}
	return g.RoundTripper.RoundTrip(r)
}

func (g gate) session() *session.Session {
	return session.New(session.Credentials{Token: cftest.Token}, session.Config{BaseURL: "https://cloudflare.invalid/client/v4", HTTPClient: &http.Client{Transport: g}})
}

// TestInstallAnother asks for the second tunnel's token while the first one's is on its way.
func TestInstallAnother(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	first, second := find(t, c, "office-gateway"), find(t, c, "home-lab")
	g := gate{RoundTripper: s, hold: func(r *http.Request) bool { return strings.HasSuffix(r.URL.Path, first.ID+"/token") }, open: make(chan struct{})}
	defer close(g.open)
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return tunnels.View{Session: g.session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	install := func(name string) {
		app.WaitFor("text:"+name, 5*time.Second)
		app.Press("text:" + name)
		app.WaitFor("id:more", 5*time.Second)
		app.Press("id:more")
		app.Press("id:show-install")
	}
	install("office-gateway")
	app.WaitFor("id:install-loading", 5*time.Second)
	app.Press("id:install-done")
	app.WaitForGone("id:install-loading", 5*time.Second)
	app.Press("label:Back")
	app.WaitForGone("id:tunnel-page", 5*time.Second)
	install("home-lab")
	app.WaitFor("id:install-command", 5*time.Second)
	token, err := c.Token(t.Context(), cftest.AccountID, second.ID)
	if err != nil || !strings.Contains(app.Find("id:install-command").Text, token) {
		t.Fatalf("the command is not home-lab's, %v", err)
	}
}

// TestRotateStillConnected goes on with the new token when only ending the connections failed, instead of offering to rotate again.
func TestRotateStillConnected(t *testing.T) {
	s := cftest.Demo()
	s.Handle("DELETE /accounts/{account}/cfd_tunnel/{tunnel}/connections", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:2 connectors", 5*time.Second)
	app.Press("id:more")
	app.Press("id:rotate")
	app.Press("id:rotate-now")
	app.Press("id:rotate-form-submit")
	app.WaitFor("id:install-command", 5*time.Second)
	app.WaitFor("text:/connectors are still connected/", 5*time.Second)
	// The dialog that asked fades out; it must not offer to rotate again.
	app.WaitForGone("id:rotate-form", 5*time.Second)
}

// TestRenamedElsewhere shows the name Refresh read.
func TestRenamedElsewhere(t *testing.T) {
	s := cftest.Demo()
	c := tunnels.NewClient(s.Session())
	app := start(t, s, 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	if err := c.Rename(t.Context(), cftest.AccountID, find(t, c, "office-gateway").ID, "headquarters"); err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:tunnel-page >> id:refresh") })
	app.Press("id:tunnel-page >> id:refresh")
	app.WaitFor("id:tunnel-page >> text:headquarters", 5*time.Second)
	app.Press("id:more")
	app.Press("id:delete")
	app.WaitFor("text:/headquarters/ >> nth=0", 5*time.Second)
	app.Type("id:delete-name", "headquarters")
	if !app.Enabled("id:delete-action") {
		t.Error("the tunnel's name of now does not confirm deleting it")
	}
}

// TestMoveBusy holds the moves while one is on its way, which would do nothing.
func TestMoveBusy(t *testing.T) {
	s := cftest.Demo()
	g := gate{RoundTripper: s, hold: func(r *http.Request) bool { return r.Method == http.MethodPut }, open: make(chan struct{})}
	app := nsgotest.Start(t, func(*core.Scope) core.Node { return tunnels.View{Session: g.session(), AccountID: cftest.AccountID} }, nsgotest.Size(900, 700), nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	app.Press("id:hostname-up")
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	if app.Enabled("id:hostname-up") {
		t.Error("a hostname can be moved while a move is on its way")
	}
	close(g.open)
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:hostname-up") })
}

func TestDelete(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:home-lab", 5*time.Second)
	app.Press("text:home-lab")
	app.WaitFor("text:1 connector", 5*time.Second)
	app.Press("id:more")
	app.Press("id:delete")
	if app.Enabled("id:delete-action") {
		t.Fatal("a tunnel is deleted without its name")
	}
	app.Type("id:delete-name", "home-lab")
	app.Press("id:delete-action")
	app.WaitFor("text:/active connections/", 5*time.Second)
	app.Press("id:delete-first")
	app.Press("id:delete-action")
	app.WaitForGone("id:tunnel-page", 5*time.Second)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.WaitForGone("text:home-lab", 5*time.Second)
}

// TestLocal offers no hostnames for a tunnel configured by a file, only its connectors.
func TestLocal(t *testing.T) {
	app := start(t, cftest.Demo(), 900)
	app.WaitFor("text:legacy-vpn", 5*time.Second)
	app.Press("text:legacy-vpn")
	app.WaitFor("text:sjc05", 5*time.Second)
	if app.Exists("id:add-hostname") {
		t.Fatal("a hostname can be added to a local configuration")
	}
	app.Press("text:sjc05")
	app.WaitFor("id:connection-info", 5*time.Second)
	app.Find("text:darwin_arm64")
}

func TestFailure(t *testing.T) {
	s := cftest.Demo()
	s.Handle("GET /accounts/{account}/cfd_tunnel", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 10000, "Authentication error")
	})
	app := start(t, s, 900)
	app.WaitFor("text:/lacks the permission/", 5*time.Second)
	s.Handle("GET /accounts/{account}/cfd_tunnel", func(r *cftest.Request) cftest.Response { return cftest.Page(r, []any{}) })
	app.Press("id:retry")
	app.WaitFor("id:empty", 5*time.Second)
}

func TestPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	app.WaitFor("text:office-gateway", 5*time.Second)
	if app.Exists("text:Created") {
		t.Fatal("the columns' titles show on a phone")
	}
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
}

// routed gives git.example.com its DNS record, which the demo's zone lacks.
func routed(t *testing.T, s *cftest.Server) *cftest.Server {
	t.Helper()
	c := tunnels.NewClient(s.Session())
	if err := c.Route(t.Context(), cftest.ZoneID, "git.example.com", find(t, c, "office-gateway").ID); err != nil {
		t.Fatal(err)
	}
	return s
}

// TestLook saves how the pages look; only a run on a platform draws.
func TestLook(t *testing.T) {
	app := start(t, routed(t, cftest.Demo()), 900)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("tunnels")
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("hostnames")
	app.Press("text:https://localhost:8443")
	app.WaitFor("id:host-dns", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("hostname")
	app.Press("id:host-form-cancel")
	app.Advance(time.Second)
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	app.Press("id:hostname-delete")
	app.WaitFor("id:remove-record", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("hostname-delete")
	app.Press("id:remove-cancel")
	app.Advance(time.Second)
	app.Press("text:Connectors")
	app.WaitFor("text:fra13", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("connectors")
	app.Press("id:more")
	app.Press("id:show-install")
	app.WaitFor("id:install-command", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("install")
	app.Press("id:install-done")
	app.Advance(time.Second)
	app.Press("id:more")
	app.Press("id:delete")
	app.Type("id:delete-name", "office-gateway")
	app.Advance(time.Second)
	app.Screenshot("delete")
}

// TestInstallSheet opens the dialog as an app that takes a phone's forms does: a sheet, no wider than the window.
func TestInstallSheet(t *testing.T) {
	s := cftest.Demo()
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchOn, Compact: ui.CompactAuto})
		return tunnels.View{Session: s.Session(), AccountID: cftest.AccountID}
	}, nsgotest.Size(390, 780), nsgotest.Environment(core.Environment{OS: core.OSIOS, Idiom: core.IdiomPhone, Locale: "en-US"}))
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Press("id:more")
	app.Press("id:show-install")
	app.WaitFor("id:install-command", 5*time.Second)
	app.Advance(time.Second)
	for _, id := range []string{"install-command", "copy-command"} {
		if f := app.Find("id:" + id).Bounds(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 390 {
			t.Errorf("%s stands at %v, past a window 390 points wide", id, f)
		}
	}
	app.Screenshot("phone-install-sheet")
}

// TestPhoneHostname keeps both dialogs of a hostname inside a narrow window, with their buttons in reach.
func TestPhoneHostname(t *testing.T) {
	app := start(t, routed(t, cftest.Demo()), 360, nsgotest.Size(360, 560))
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:https://localhost:8443", 5*time.Second)
	inside := func(ids ...string) {
		t.Helper()
		for _, id := range ids {
			if f := app.Find("id:" + id).WindowFrame(); f.Origin.X < 0 || f.Origin.X+f.Size.Width > 360 || f.Origin.Y+f.Size.Height > 560 {
				t.Errorf("%s stands at %v, past a window of 360 by 560 points", id, f)
			}
		}
	}
	app.Press("text:https://localhost:8443")
	app.WaitFor("id:host-dns", 5*time.Second)
	app.Advance(time.Second)
	inside("host-form-submit", "host-name", "host-delete")
	app.Screenshot("phone-hostname")
	app.Press("id:host-form-cancel")
	app.Advance(time.Second)
	app.Press("id:hostname-git.example.com >> id:hostname-menu")
	app.Press("id:hostname-delete")
	app.WaitFor("id:remove-record", 5*time.Second)
	app.Advance(time.Second)
	inside("remove-record", "remove-action")
	app.Screenshot("phone-hostname-delete")
}

func TestLookPhone(t *testing.T) {
	app := start(t, cftest.Demo(), 390)
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Screenshot("phone-tunnels")
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("phone-hostnames")
	app.Press("id:more")
	app.Press("id:show-install")
	app.WaitFor("id:install-command", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("phone-install")
}

func TestLookDark(t *testing.T) {
	app := start(t, cftest.Demo(), 900, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en-US", Dark: true}))
	app.WaitFor("text:office-gateway", 5*time.Second)
	app.Press("text:office-gateway")
	app.WaitFor("text:git.example.com", 5*time.Second)
	app.Advance(time.Second)
	app.Screenshot("dark-hostnames")
}

// TestScrollPast asks for the connectors of the tunnels that stay in view, not of the hundreds scrolled past.
func TestScrollPast(t *testing.T) {
	s := cftest.Demo()
	all := make([]map[string]any, 500)
	for i := range all {
		all[i] = map[string]any{"id": fmt.Sprintf("%032d", i), "name": fmt.Sprintf("tunnel-%03d", i), "status": "healthy", "config_src": "cloudflare", "connections": []any{}, "created_at": "2026-01-02T03:04:05Z"}
	}
	s.Handle("GET /accounts/{account}/cfd_tunnel", func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	s.Handle("GET /accounts/{account}/cfd_tunnel/{tunnel}/connections", func(*cftest.Request) cftest.Response {
		return cftest.Result([]map[string]any{{"id": "0123", "conns": []any{}}, {"id": "4567", "conns": []any{}}, {"id": "89ab", "conns": []any{}}})
	})
	asked := func() (n int) {
		for _, r := range s.Requests() {
			if strings.HasSuffix(r, "/connections") {
				n++
			}
		}
		return n
	}
	app := start(t, s, 900)
	app.WaitFor("id:tunnel-"+all[0]["id"].(string)+" >> text:3", 5*time.Second)
	first := asked()
	last := "id:tunnel-" + all[499]["id"].(string)
	app.WaitUntil(5*time.Second, func() bool {
		patient.ScrollOn(app, "id:tunnel", 4000)
		return app.Exists(last)
	})
	app.WaitFor(last+" >> text:3", 5*time.Second)
	if n := asked() - first; first > 60 || n > 150 {
		t.Fatalf("%d requests to open the list and %d to scroll to its end", first, n)
	}
}

// TestConfigureUnread changes nothing when the configuration could not be read: what it writes back would take every other hostname away.
func TestConfigureUnread(t *testing.T) {
	for name, fault := range map[string]faulty.Fault{"no result": faulty.NoResult, "null result": faulty.NullResult} {
		s := faulty.New(cftest.Demo())
		c := tunnels.NewClient(s.Session())
		id := find(t, c, "office-gateway").ID
		rule := s.Fail(faulty.At(http.MethodGet, "/configurations"), fault)
		_, err := c.Configure(t.Context(), cftest.AccountID, id, func(c *tunnels.Config) error {
			c.Hosts = append(c.Hosts, tunnels.Host{Hostname: "new.example.com", Service: "http://localhost:1"})
			return nil
		})
		rule.Stop()
		after, readErr := c.Config(t.Context(), cftest.AccountID, id)
		if err == nil || readErr != nil || len(after.Hosts) != 4 {
			t.Errorf("%s: Configure = %v and left the hostnames %+v", name, err, after.Hosts)
		}
	}
}
