package console_test

import (
	"fmt"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/exampletest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// A service of the app's own stands in the sidebar with the console's.
func ExampleView_ownService() {
	word := func(s string) func(*core.Scope) string { return func(*core.Scope) string { return s } }
	onCall := console.Service{
		ID: "oncall", Section: word("My company"), Title: word("On call"), Icon: lucide.Phone,
		View: func(_ *session.Session, account session.Account) core.Node {
			return console.Page{Title: "On call", Body: core.Text{Content: "Mika answers for " + account.Name}}
		},
	}
	view := console.View{Session: cftest.Demo().Session(), Services: append(console.Services(), onCall)}

	// An app gives it to nsgo.SetMainView. This window is in memory, as a test's is.
	window, end := exampletest.Show(func(*core.Scope) core.Node { return view })
	defer end()
	window.WaitFor("id:service-oncall", 5*time.Second)
	window.Press("id:service-oncall")
	window.WaitFor("text:Mika answers for Acme Labs", 5*time.Second)
	fmt.Println("the app's service shows")
	// Output: the app's service shows
}

// A page of the app's own stands with those of each website, such as DNS and rules.
func ExampleView_ownPage() {
	deploys := zones.Page{
		ID: "deploys", Title: func(*core.Scope) string { return "Deploys" }, Icon: lucide.Rocket,
		View: func(_ *session.Session, zone zones.Zone, back func()) core.Node {
			return console.Page{Title: "Deploys", Back: back, Body: core.Text{Content: "Deploys of " + zone.Name}}
		},
	}
	view := console.View{Session: cftest.Demo().Session(), Services: console.Services(deploys)}

	window, end := exampletest.Show(func(*core.Scope) core.Node { return view })
	defer end()
	window.WaitFor("id:service-zones", 5*time.Second)
	window.Press("id:service-zones")
	window.WaitFor("id:zone-"+cftest.ZoneID, 5*time.Second)
	window.Press("id:zone-" + cftest.ZoneID)
	window.WaitFor("id:page-deploys", 5*time.Second)
	window.Press("id:page-deploys")
	window.WaitFor("text:Deploys of example.com", 5*time.Second)
	fmt.Println("the app's page shows for the website")
	// Output: the app's page shows for the website
}
