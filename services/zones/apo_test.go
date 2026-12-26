package zones_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func apoOf(t *testing.T, c *zones.Client) zones.APO {
	t.Helper()
	v, err := c.Setting(t.Context(), cftest.ZoneID, zones.PlatformOptimization)
	if err != nil {
		t.Fatal(err)
	}
	a, err := v.APO()
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// TestAPO changes one part of the setting, and sends back all the others as they are now, those without a name here among them.
func TestAPO(t *testing.T) {
	s := cftest.Demo()
	c, ctx := zones.NewClient(s.Session()), t.Context()
	if a := apoOf(t, c); !a.Enabled || a.ByDevice || !a.Plugin || !a.WordPress || !a.Proxied || !slices.Equal(a.Hostnames, []string{"blog.example.com"}) {
		t.Errorf("APO = %+v", a)
	}
	if _, err := c.UpdateAPO(ctx, cftest.ZoneID, func(a *zones.APO) { a.ByDevice = true }); err != nil {
		t.Fatal(err)
	}
	if a := apoOf(t, c); !a.Enabled || !a.ByDevice || len(a.Hostnames) != 1 {
		t.Errorf("after the change it is %+v", a)
	}
	now, body := `{"enabled":true,"cf":true,"wordpress":true,"wp_plugin":true,"hostnames":["a.example"],"cache_by_device_type":true,"later":{"a":1}}`, ""
	s.Handle("GET /zones/{zone}/settings/automatic_platform_optimization", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "automatic_platform_optimization", "value": json.RawMessage(now)})
	})
	s.Handle("PATCH /zones/{zone}/settings/automatic_platform_optimization", func(r *cftest.Request) cftest.Response {
		body = string(r.Body)
		return cftest.Refuse(http.StatusForbidden, 9109, "Unauthorized to access requested resource")
	})
	off := func(a *zones.APO) { a.Enabled = false }
	if _, err := c.UpdateAPO(ctx, cftest.ZoneID, off); session.KindOf(err) != session.KindForbidden {
		t.Errorf("refused, UpdateAPO = %v", err)
	}
	if want := `{"value":{"cache_by_device_type":true,"cf":true,"enabled":false,"hostnames":["a.example"],"later":{"a":1},"wordpress":true,"wp_plugin":true}}`; body != want {
		t.Errorf("UpdateAPO sends %s, want %s", body, want)
	}
	now = "null"
	_, _ = c.UpdateAPO(ctx, cftest.ZoneID, off)
	if want := `{"value":{"cache_by_device_type":false,"cf":false,"enabled":false,"hostnames":[],"wordpress":false,"wp_plugin":false}}`; body != want {
		t.Errorf("without a value UpdateAPO sends %s, want %s", body, want)
	}
	if _, err := (zones.Setting{ID: zones.SSLMode, Value: "full"}).APO(); err == nil {
		t.Error("another setting reads as APO")
	}
}

// TestAPOSwitch turns it off and on in a phone's width, and goes back when Cloudflare refuses.
func TestAPOSwitch(t *testing.T) {
	s := cftest.Demo()
	c := zones.NewClient(s.Session())
	app := show(t, zones.Speed{Session: s.Session(), ZoneID: cftest.ZoneID}, 360, nsgotest.Size(360, 1200))
	app.WaitFor("id:automatic_platform_optimization-row >> text:blog.example.com", 5*time.Second)
	for id, label := range map[string]string{"automatic_platform_optimization": "Automatic Platform Optimization", "apo-by-device": "Cache by device type"} {
		if got := app.Find("id:" + id).Props.Label; got != label {
			t.Errorf("%s reads %q", id, got)
		}
		fits(t, app, "id:"+id+"-row", 360)
	}
	app.Press("id:apo-by-device")
	app.WaitUntil(5*time.Second, func() bool { return apoOf(t, c).ByDevice })
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:automatic_platform_optimization") })
	app.Press("id:automatic_platform_optimization")
	app.WaitForGone("id:apo-by-device", 5*time.Second)
	if a := apoOf(t, c); a.Enabled || !a.ByDevice || len(a.Hostnames) != 1 {
		t.Errorf("off it is %+v", a)
	}
	s.Handle("PATCH /zones/{zone}/settings/automatic_platform_optimization", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(http.StatusForbidden, 1015, "Not allowed to edit setting for automatic_platform_optimization")
	})
	app.WaitUntil(5*time.Second, func() bool { return app.Enabled("id:automatic_platform_optimization") })
	app.Press("id:automatic_platform_optimization")
	app.WaitFor("text:/Not allowed to edit setting/", 5*time.Second)
	if app.Exists("id:automatic_platform_optimization-row >> state:checked") {
		t.Error("the switch keeps a change Cloudflare refused")
	}
}

// TestAPOPlan says that the free plan has none, and that a site without Cloudflare's plugin needs it.
func TestAPOPlan(t *testing.T) {
	s := cftest.Demo()
	list, err := zones.NewClient(s.Session()).List(t.Context(), cftest.AccountID)
	i := slices.IndexFunc(list, func(z zones.Zone) bool { return z.Name == "acme-shop.example" })
	if err != nil || i < 0 {
		t.Fatalf("List = %+v, %v", list, err)
	}
	app := show(t, zones.Speed{Session: s.Session(), ZoneID: list[i].ID}, 900, nsgotest.Size(900, 1200))
	app.WaitFor("id:automatic_platform_optimization-row >> text:Fixed by the plan", 5*time.Second)
	if app.Enabled("id:automatic_platform_optimization") {
		t.Error("the free plan can turn it on")
	}
	s.Handle("GET /zones/{zone}/settings/automatic_platform_optimization", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"id": "automatic_platform_optimization", "value": map[string]any{"enabled": false, "wp_plugin": false}, "editable": true})
	})
	app = show(t, zones.Speed{Session: s.Session(), ZoneID: cftest.ZoneID}, 900, nsgotest.Size(900, 1200))
	app.WaitFor("id:automatic_platform_optimization-row >> text:/Needs Cloudflare's plugin/", 5*time.Second)
}

// TestLookAPO saves how the section looks.
func TestLookAPO(t *testing.T) {
	for width, name := range map[core.Points]string{900: "", 360: "phone-"} {
		options := []nsgotest.Option{nsgotest.Size(width, 900)}
		if width == 360 {
			options = append(options, nsgotest.Locale("zh-CN"))
		}
		app := show(t, zones.Speed{Session: cftest.Demo().Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com", AccountID: cftest.AccountID}, width, options...)
		app.WaitFor("id:apo-by-device", 5*time.Second)
		app.Advance(time.Second)
		app.Screenshot(name + "speed-apo")
	}
}
