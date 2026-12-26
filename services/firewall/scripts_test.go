package firewall_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall"
)

// TestScriptsClient reads every page, each script once, and takes an answer with fields missing.
func TestScriptsClient(t *testing.T) {
	s := cftest.Demo()
	c := firewall.NewClient(s.Session())
	now, err := c.Scripts(t.Context(), cftest.ZoneID)
	if err != nil || !now.Watched || len(now.List) != 4 {
		t.Fatalf("Scripts = %+v, %v", now, err)
	}
	if first := now.List[0]; !first.Malicious() || first.Integrity != 4 || len(first.Pages) != 1 || first.Categories[0] != "Malware" || now.List[1].Malicious() || now.List[2].Malicious() {
		t.Errorf("the scripts are %+v", now.List)
	}
	if now, err = c.Scripts(t.Context(), otherZone); err != nil || now.Watched || len(now.List) != 0 {
		t.Errorf("Scripts of a zone that does not look for them = %+v, %v", now, err)
	}
	many := make([]map[string]any, 230)
	for i := range many {
		many[i] = map[string]any{"id": fmt.Sprint(i % 229), "url": "https://example.com/a.js"}
	}
	s.Handle("GET /zones/{zone}/page_shield/scripts", func(r *cftest.Request) cftest.Response { return cftest.Page(r, many) })
	if now, err = c.Scripts(t.Context(), cftest.ZoneID); err != nil || len(now.List) != 229 {
		t.Errorf("%d scripts of several pages, %v", len(now.List), err)
	}
}

func openScripts(t *testing.T, s *cftest.Server, zone string, width core.Points) *nsgotest.App {
	t.Helper()
	app := startZone(t, s, zone, width, false)
	app.WaitFor("id:more", wait)
	app.Press("id:more")
	app.WaitFor("id:open-client-scripts", wait)
	app.Press("id:open-client-scripts")
	return app
}

func TestScripts(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		app := openScripts(t, cftest.Demo(), cftest.ZoneID, width)
		app.WaitFor("text:https://cdn.example.net/checkout.js", wait)
		app.Find("text:Malicious")
		app.Type("id:search", "help")
		app.WaitForGone("text:https://cdn.example.net/checkout.js", wait)
		app.Press("text:https://widgets.example.org/chat.js")
		app.WaitFor("id:script-info", wait)
		app.Find("id:script-info >> text:Rarely seen")
		if app.Exists("text:/Integrity score/") {
			t.Error("a script nobody looked into has a score")
		}
	}
	app := openScripts(t, cftest.Demo(), otherZone, 1000)
	app.WaitFor("id:scripts-off", wait)
	s := cftest.Demo()
	s.Handle("GET /zones/{zone}/page_shield", func(*cftest.Request) cftest.Response { return cftest.Refuse(403, 10000, "Authentication error") })
	app = openScripts(t, s, cftest.ZoneID, 360)
	app.WaitFor("id:failure", wait)
}

func TestLookScripts(t *testing.T) {
	for name, width := range map[string]core.Points{"": 1000, "phone-": 360} {
		t.Run(name, func(t *testing.T) {
			app := openScripts(t, cftest.Demo(), cftest.ZoneID, width)
			app.WaitFor("text:https://cdn.example.net/checkout.js", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "client-scripts")
			app.Press("text:https://cdn.example.net/checkout.js")
			app.WaitFor("id:script-info", wait)
			app.Advance(time.Second)
			app.Screenshot(name + "client-script")
		})
	}
}
