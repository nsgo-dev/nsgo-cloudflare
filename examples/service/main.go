// Command service adds a small service of its own to the console: ips.go has its client, view.go its view, and main_test.go tests both without an account. It reads a token from CLOUDFLARE_API_TOKEN, and shows sample data without one.
package main

import (
	"os"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() { nsgo.Run(App, nsgo.WindowSize(1000, 680)) }

// App opens the window.
func App(app *core.Scope) {
	s := demo().Session()
	if c := (session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}); c.Valid() {
		s = session.New(c, session.Config{})
	}
	nsgo.SetMainView(app, func(*core.Scope) core.Node {
		return console.View{Session: s, Services: append(console.Services(), addresses())}
	})
}

// demo is the sample account with an answer to what the app's own service asks, which cftest does not know.
func demo() *cftest.Server {
	fake := cftest.Demo()
	fake.Handle("GET /ips", func(*cftest.Request) cftest.Response {
		return cftest.Result(map[string][]string{"ipv4_cidrs": {"192.0.2.0/24", "198.51.100.0/24"}, "ipv6_cidrs": {"2001:db8::/32"}})
	})
	return fake
}
