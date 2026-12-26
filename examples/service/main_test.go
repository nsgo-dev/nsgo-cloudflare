package main

import (
	"slices"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

const wait = 5 * time.Second

func start(t *testing.T, fake *cftest.Server, width core.Points) *nsgotest.App {
	t.Helper()
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return console.View{Session: fake.Session(), Services: append(console.Services(), addresses())}
	}, nsgotest.Size(width, 700))
	app.WaitFor("id:service-addresses", wait)
	app.Press("id:service-addresses")
	return app
}

func TestRanges(t *testing.T) {
	r, err := Client{demo().Session()}.Ranges(t.Context())
	if err != nil || !slices.Equal(r.IPv4, []string{"192.0.2.0/24", "198.51.100.0/24"}) || !slices.Equal(r.IPv6, []string{"2001:db8::/32"}) {
		t.Fatalf("%+v, %v", r, err)
	}
}

func TestView(t *testing.T) {
	for _, width := range []core.Points{1000, 360} {
		app := start(t, demo(), width)
		app.WaitFor("text:2001:db8::/32", wait)
		app.Press("id:copy")
		if want := "192.0.2.0/24\n198.51.100.0/24\n2001:db8::/32"; app.Clipboard != want {
			t.Errorf("at %v points: copied %q", width, app.Clipboard)
		}
	}
}

func TestRefused(t *testing.T) {
	fake := demo()
	fake.Handle("GET /ips", func(*cftest.Request) cftest.Response { return cftest.Refuse(400, 7003, "Could not route to /ips") })
	app := start(t, fake, 1000)
	app.WaitFor("text:Could not route to /ips", wait)
	fake.Handle("GET /ips", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string]any{"ipv4_cidrs": []string{"203.0.113.0/24"}})
	})
	app.Press("id:retry")
	app.WaitFor("text:203.0.113.0/24", wait)
}

func TestLook(t *testing.T) {
	for name, width := range map[string]core.Points{"service": 1000, "phone-service": 360} {
		app := start(t, demo(), width)
		app.WaitFor("text:2001:db8::/32", wait)
		app.Screenshot(name)
	}
}
