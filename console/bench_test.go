package console_test

import (
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func BenchmarkConsoleZones2000Filter(b *testing.B) {
	s := cftest.Demo()
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	all := make([]map[string]any, 2000)
	for i := range all {
		all[i] = map[string]any{
			"id":           fmt.Sprintf("%032d", i),
			"name":         fmt.Sprintf("scale-%05d.example.com", i),
			"status":       "active",
			"paused":       false,
			"type":         "full",
			"account":      map[string]any{"id": cftest.AccountID, "name": "Acme Labs"},
			"plan":         map[string]any{"name": "Pro Website"},
			"name_servers": []string{"ns1.cloudflare.com", "ns2.cloudflare.com"},
			"created_on":   ts,
			"activated_on": ts,
		}
	}
	s.Handle("GET /zones", func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	services := console.Services()
	zonesView := services[slices.IndexFunc(services, func(v console.Service) bool { return v.ID == "zones" })].View
	ses := s.Session()
	app := nsgotest.Start(b, func(*core.Scope) core.Node {
		return console.View{
			Session: ses,
			Services: []console.Service{{
				ID:      "zones",
				Section: words("S"),
				Title:   words("Zones"),
				Icon:    services[0].Icon,
				View: func(*session.Session, session.Account) core.Node {
					return zonesView(ses, session.Account{ID: cftest.AccountID, Name: "Acme Labs"})
				},
			}},
		}
	}, nsgotest.Size(1000, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitUntil(15*time.Second, func() bool { return len(app.Query("id:zone >> role:button")) > 0 })
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Type("id:search", "01999")
		app.Clear("id:search")
	}
}

func BenchmarkConsoleFinder2000Zones(b *testing.B) {
	s := cftest.Demo()
	ts := time.Date(2026, 12, 1, 9, 30, 0, 0, time.UTC)
	all := make([]map[string]any, 2000)
	for i := range all {
		all[i] = map[string]any{
			"id":           fmt.Sprintf("%032d", i),
			"name":         fmt.Sprintf("scale-%05d.example.com", i),
			"status":       "active",
			"paused":       false,
			"type":         "full",
			"account":      map[string]any{"id": cftest.AccountID, "name": "Acme Labs"},
			"plan":         map[string]any{"name": "Pro Website"},
			"name_servers": []string{"ns1.cloudflare.com", "ns2.cloudflare.com"},
			"created_on":   ts,
			"activated_on": ts,
		}
	}
	s.Handle("GET /zones", func(r *cftest.Request) cftest.Response { return cftest.Page(r, all) })
	ses := s.Session()
	app := nsgotest.Start(b, func(*core.Scope) core.Node {
		return console.View{
			Session:  ses,
			Services: console.Services(),
		}
	}, nsgotest.Size(1000, 700), nsgotest.Environment(core.Environment{OS: core.OSLinux, Idiom: core.IdiomDesktop, Locale: "en-US"}))
	app.WaitFor("id:find-anything", 15*time.Second)
	app.Press("id:find-anything")
	app.WaitFor("id:finder", 15*time.Second)
	app.WaitForGone("id:finder-loading", 15*time.Second)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		app.Type("id:finder", "scale-01999 dns")
		app.Clear("id:finder")
	}
}
