// Command embed is an app of one's own on this module's parts: the console with two services, a page of the app beside them. It reads a token from CLOUDFLARE_API_TOKEN, and shows sample data without one.
package main

import (
	"os"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() { nsgo.Run(App, nsgo.WindowSize(1000, 680)) }

// App opens the window.
func App(app *core.Scope) {
	s := cftest.Demo().Session()
	if c := (session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}); c.Valid() {
		s = session.New(c, session.Config{})
	}
	nsgo.SetMainView(app, func(*core.Scope) core.Node {
		return console.View{Session: s, Services: services()}
	})
}

// services keeps two of the console's own and adds one of the app's.
func services() []console.Service {
	var kept []console.Service
	for _, s := range console.Services() {
		if s.ID == "zones" || s.ID == "r2" {
			kept = append(kept, s)
		}
	}
	word := func(s string) func(*core.Scope) string { return func(*core.Scope) string { return s } }
	return append(kept, console.Service{ID: "about", Section: word("My company"), Title: word("On call"), Icon: lucide.Phone,
		View: func(_ *session.Session, a session.Account) core.Node {
			return console.Page{Title: "On call", Body: core.VStack(core.Style{Padding: core.All(24), Gap: 8},
				core.Text{Content: a.Name, Style: ui.TypeTitle},
				core.Text{Content: "Any view of the app's can stand here, with the session and the account."})}
		}})
}
