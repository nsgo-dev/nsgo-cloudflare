package console_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/cloudflare/cloudflare-go/v7/option"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/faulty"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/late"
)

// TestSeenService opens a service again: its list is there before Cloudflare answers, and what was deleted meanwhile is not. A console that was closed, as by signing out, leaves nothing to the next one.
func TestSeenService(t *testing.T) {
	headless(t)
	s := late.New(cftest.Demo())
	ses := s.Session()
	var open *core.Signal[bool]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		open = core.NewSignal(cx, true)
		return core.Show{When: open.Get, Then: func(*core.Scope) core.Node { return console.View{Session: ses} }}
	}, nsgotest.Size(1100, 800), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	const row = "text:feature-flags"
	walk(app, "id:service-kv", row, "label:Back", "id:service-queues")
	app.WaitFor("id:queue", wait)

	again := s.Hold("GET", "/storage/kv/namespaces")
	app.Press("id:service-kv")
	again.Given()
	app.Settle()
	if !app.Exists(row) {
		t.Error("a list seen before waits for Cloudflare")
	}
	again.Arrive()

	app.Press("id:service-queues")
	app.WaitFor("id:queue", wait)
	if err := ses.JSON(t.Context(), "DELETE", "accounts/"+cftest.AccountID+"/storage/kv/namespaces/none", nil, nil, nil); err == nil {
		t.Error("there is a namespace called none")
	}
	again = s.Hold("GET", "/storage/kv/namespaces")
	app.Press("id:service-kv")
	again.Given()
	app.Settle()
	if app.Exists(row) {
		t.Error("a list from before a write shows")
	}
	again.Arrive()
	app.WaitFor(row, wait)

	app.Post(func() { open.Set(false) })
	app.Settle()
	again = s.Hold("GET", "/storage/kv/namespaces")
	app.Post(func() { open.Set(true) })
	walk(app, "id:service-kv")
	again.Given()
	app.Settle()
	if app.Exists(row) {
		t.Error("a console shows what one before it loaded")
	}
	again.Arrive()
	app.WaitFor(row, wait)
}

// anew are the places that wait for Cloudflare each time they open: settings, which are edited as they are, charts and what else is of the moment, long lists that come in pages, and what has a secret in it or is only opened once.
var anew = map[string][]string{
	"access":         {"logins"},
	"aigateway":      {"gateway", "log"},
	"aisearch":       {"instance", "items"},
	"audit":          {"list"},
	"billing":        {"usage", "product", "limits"},
	"d1":             {"table"},
	"devices":        {"device", "profile", "split tunnels", "local domains"},
	"durableobjects": {"objects"},
	"gateway":        {"list", "activity"},
	"home":           {"summary"},
	"hyperdrive":     {"form"},
	"members":        {"roles", "invite"},
	"notifications":  {"history"},
	"pipelines":      {"pipeline"},
	"queues":         {"messages"},
	"r2":             {"bucket", "folder", "object", "catalog", "migration", "metrics", "access keys"},
	"registrar":      {"search", "offer"},
	"securitycenter": {"insight"},
	"stream":         {"input"},
	"tokens":         {"new"},
	"tunnels":        {"private routes"},
	"vectorize":      {"vectors", "vector"},
	"webanalytics":   {"site"},
	"workers":        {"code"},
	"workersai":      {"list", "model"},
	"workflows":      {"instance"},
	"zones":          {"dns queries", "dns settings", "caching", "ssl", "security", "speed", "crawlers", "crawler referrals", "error pages", "snippet", "events", "top events", "managed ruleset", "security.txt"},
}

// TestSeenPlaces opens each place again while Cloudflare does not answer: what it showed is there, with all that leads to it.
func TestSeenPlaces(t *testing.T) {
	headless(t)
	for _, p := range places {
		if slices.Contains(anew[p.service], p.name) {
			continue
		}
		t.Run(p.service+" "+p.name, func(t *testing.T) {
			t.Parallel()
			other, one := "lists", "text:office_ips"
			if p.service == other {
				other, one = "queues", "text:newsletter"
			}
			s := faulty.New(cftest.Demo())
			two := slices.DeleteFunc(console.Services(), func(s console.Service) bool { return s.ID != p.service && s.ID != other })
			app := start(t, 1340, console.View{Session: s.Session(option.WithMaxRetries(0)), Services: two})
			there := []string{"id:service-" + p.service}
			there = append(there, p.before...)
			if p.open != "" {
				there = append(there, p.open)
			}
			walk(app, there...)
			app.WaitFor(p.has, wait)
			app.WaitForGone("id:loading", wait)
			app.WaitUntil(wait, func() bool { return !app.Exists("id:refresh") || app.Enabled("id:refresh >> nth=0") })
			walk(app, "id:service-"+other)
			app.WaitFor(one, wait)
			s.Fail(faulty.Every, faulty.Silent)
			walk(app, there...)
			app.WaitFor(p.has, wait)
		})
	}
}

// TestLookOutdated saves how a list looks that cannot be read again.
func TestLookOutdated(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		s := faulty.New(cftest.Demo())
		app := start(t, width, console.View{Session: s.Session(option.WithMaxRetries(0))})
		walk(app, "id:service-queues")
		app.WaitFor("id:queue", wait)
		s.Fail(faulty.Every, faulty.Unreachable)
		walk(app, "id:refresh")
		app.WaitFor("id:outdated", wait)
		app.Advance(time.Second)
		if b := app.Find("id:outdated >> role:button").Bounds(); b.Origin.X+b.Size.Width > width {
			t.Errorf("the button stands at %+v in a window %v wide", b, width)
		}
		app.Screenshot(fmt.Sprintf("outdated-%v", width))
	}
}

func chosen(ids ...string) []console.Service {
	var list []console.Service
	for _, s := range console.Services() {
		for _, id := range ids {
			if s.ID == id {
				list = append(list, s)
			}
		}
	}
	return list
}
