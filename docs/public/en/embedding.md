---
title: Embedding views
description: Show one Cloudflare service or the whole console in your own NSGo app, with pages of your own beside.
group: Go packages
order: 6
---

A `View` is a `core.Node` that fills what holds it. Give it a session and an ID:

```go
package main

import (
	"os"

	"github.com/nsgo-dev/nsgo"
	"github.com/nsgo-dev/nsgo/core"

	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() { nsgo.Run(App, nsgo.WindowSize(900, 640)) }

// App opens the window.
func App(app *core.Scope) {
	s := session.New(session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}, session.Config{})
	nsgo.SetMainView(app, func(*core.Scope) core.Node {
		return dns.View{Session: s, ZoneID: os.Getenv("ZONE_ID"), ZoneName: "example.com"}
	})
}
```

[`examples/embed`](../../../examples/embed/main.go) is a whole app with the console, which shows sample data when it has no token. [`examples/service`](../../../examples/service/main.go) adds a service of its own to it: a client, a view and their tests.

## Add the module

In an [NSGo app](https://nsgo.dev/docs/getting-started/) with Go 1.27.5 or later:

```sh
go get github.com/nsgo-dev/nsgo-cloudflare
```

Until there is a release, this also moves NSGo in your `go.mod` to the nightly this module requires. `nsgo add` refuses that move, so use `go get`.

## Show one service

Views of an account take `Session` and `AccountID`. Those of a website take `Session`, `ZoneID` and `ZoneName`, and `email.View` and `loadbalancing.View` take `AccountID` too. [Services](services.md) lists the packages of each kind, and [Find the IDs](clients.md#find-the-ids) says where the IDs come from.

Some take more:

| Field | Views | Purpose |
| --- | --- | --- |
| `Back` | Every one | Puts a back button before the first page's title, for a view that is a page of your own navigation |
| `AccountID` | `dns`, `rules`, `firewall`, `waitingrooms`, `customhostnames`, `zaraz`, `logpush` of a website; `Caching`, `SSL`, `Speed`, `SpeedTests`, `HealthChecks` and `Crawlers` of `zones` | Has **Open in dashboard** go to the account without asking which. The request trace of `rules` needs it |
| `Free` | `dns`; `HealthChecks` and `Crawlers` of `zones` | Leaves out what a zone on the free plan does not have, such as tags of DNS records |
| `Scan` | `dns` | Opens the scan for the records the domain has at its present DNS provider over the zone's |
| `Item` | Every one that lists what has a page: all but `home`, `account`, `audit`, `billing` and those of a website | Opens the item with this ID or name over the list, with its jurisdiction or namespace before it where the package says so, as in `eu/backups` for `r2`. One that is gone says so and leaves the list |
| `Open` | `home` | Opens what a row is about, given the ID of its service and that service's `Item`. The console sets it itself |
| `Page` | `zones` | Opens the page with this ID over the overview of the website `Item` |
| `Pages` | `zones.View`, `zones.ZoneView` | What a website opens beside its overview, `zones.Pages()` when nil |

[An example that runs](../../../services/r2/example_test.go) has a bucket as a page of an app, with `Item` and `Back`.

`zones.Pages()` has DNS, caching, SSL/TLS, security, speed, speed tests, health checks and AI crawlers. Append a `zones.Page` for others, such as `email`, `rules`, `firewall`, `loadbalancing`, `customhostnames`, `zaraz`, `waitingrooms`, `logpush` or your own; the console already shows those, and [takes yours](#add-a-page-to-each-website).

## Show the console

`console.View` has every service in a sidebar under the account switcher, whose info button shows the account's ID and what the session signs in with. It shows one column at a time in a window narrower than 720 points:

```go
console.View{Session: s}
```

| Field | Purpose |
| --- | --- |
| `Services` | What the sidebar lists, `console.Services()` when nil |
| `Selected`, `Account` | Signals with the IDs of the service and the account, for an app that opens where the user left |
| `Place` | A signal with where the user is: the service, the item open in it and the page of a website. Setting it leads there without a question: let a [`Leaver`](#ask-before-closing) ask before that |
| `Link` | Gives the address, in a URL scheme of your app, of a place in an account. The menus of the pages then have **Copy link** |
| `Marks` | A `console.Keeper` that keeps what the user pins and opened lately. The menus then have **Pin**, and the sidebar and the finder show both |
| `ServicesFunc` | The services as a function, for an app whose user hides or orders them while the console shows |
| `Opened` | Starts a phone with the selected service instead of the sidebar |
| `Footer` | Nodes under the sidebar, such as a settings button |
| `Back` | Leads out of the console, by a button before the account and the system's back. The console asks first when something is not saved |

`console.Services()` returns a slice of your own: filter it by `ID`, or append to it. What you pass to it becomes [a page of each website](#add-a-page-to-each-website).

`console.ParseDashboardURL` turns an address of Cloudflare's dashboard into a `Place` and the account it names, for an app that takes one the user pasted.

### Keep pins

A `console.Keeper` gives and takes the `Marks` of an account: the names and IDs of what is pinned and what was open lately. Read a signal in `Marks`, and the console follows it. This one keeps them in the app's storage:

```go
type pins struct {
	stored *core.Persisted[map[string]console.Marks]
}

func (p pins) Marks(account string) console.Marks { return p.stored.Get()[account] }

func (p pins) Keep(account string, m console.Marks) {
	all := maps.Clone(p.stored.GetUntracked())
	all[account] = m
	_ = p.stored.Set(all)
}

keeper := pins{core.NewPersisted(cx, "pins", map[string]console.Marks{}, core.PersistOptions{})}
console.View{Session: s, Marks: keeper}
```

Call `Reset` on the stored value when the user signs out.

## Ask before closing

A view may hold text that is not saved, or a file on its way. Before your app signs out, closes the page or quits, let a `console.Leaver` ask. It works for the console and for one service's view:

```go
func page(cx *core.Scope, s *session.Session, signOut func()) core.Node {
	leaver := console.NewLeaver(cx)
	return core.VStack(ui.FillRest, leaver,
		ui.Button{Text: "Sign out", OnPress: func() { leaver.Ask(signOut) }},
		console.View{Session: s})
}
```

`Unsaved` reports whether something would be lost, for a question of your own. What `View.Back` runs has been asked about already.

## Add a page of your own

```go
func onCall() console.Service {
	word := func(s string) func(*core.Scope) string { return func(*core.Scope) string { return s } }
	return console.Service{
		ID: "oncall", Section: word("My company"), Title: word("On call"), Icon: lucide.Phone,
		View: func(_ *session.Session, account session.Account) core.Node {
			return console.Page{Title: "On call", Body: core.Text{Content: account.Name}}
		},
	}
}

func myConsole(s *session.Session) core.Node {
	return console.View{Session: s, Services: append(console.Services(), onCall())}
}
```

- `console.Page` draws the title bar, whose back button leads to the sidebar in a narrow window. If you draw your own, `console.Back` gives that way back.
- `console.Hold(cx, lost)` has the console ask before it leaves a page while `lost` returns true, as with text not saved.
- `Permissions` are those of a token that your page needs, such as `{Key: "stream", Type: "edit"}`, for [the sign-in page](#ask-for-the-credentials) to ask for.
- `Section` and `Title` are functions so that they can follow the language. Services of one section stand together when they follow each other in the slice.
- [`examples/service`](../../../examples/service/view.go) loads what its page shows, with a way to try again after a failure. [Two examples that run](../../../console/example_test.go) have a service and a website's page of an app's own.

### Say why a request failed

`console.Explain(cx, err)` is what the console's pages say of a failure, in the user's language: the token lacks a permission, Cloudflare asks to wait five minutes, no answer came. For anything else it is what Cloudflare said:

```go
core.Text{ContentFunc: func() string { return console.Explain(cx, records.Err()) }}
```

It is empty without an error. [`session.KindOf`](clients.md#handle-failures) tells your code what kind of failure it is.

## Add a page to each website

A website's overview opens the console's pages, such as DNS and rules. Pass yours to `console.Services`, and they stand after those:

```go
func deploys() zones.Page {
	return zones.Page{
		ID: "deploys", Title: func(*core.Scope) string { return "Deploys" }, Icon: lucide.Rocket,
		View: func(_ *session.Session, zone zones.Zone, back func()) core.Node {
			return console.Page{Title: "Deploys", Back: back, Body: core.Text{Content: zone.Name}}
		},
	}
}

func myConsole(s *session.Session) core.Node {
	return console.View{Session: s, Services: console.Services(deploys())}
}
```

- `ID` must be none that the console has, such as `dns` or `rules`.
- `Back` of `console.Page` is what the page was given, and puts a back button before the title. If you draw your own title bar, call it from there.
- To leave some of the console's own out, show `zones.View` as a service of your own, with the `Pages` you choose.

## Show it without changes

Give the console a session that [only reads](clients.md#only-read), and it shows everything but offers no change:

```go
func look(credentials session.Credentials) core.Node {
	return console.View{Session: session.New(credentials, session.Config{ReadOnly: true})}
}
```

- The buttons that add something are gone. A form shows what it holds and only closes, and what asks for a name before it deletes cannot be confirmed.
- Other buttons and switches stay. Pressing one changes nothing, and the page says so.
- A service's own view, such as `dns.View`, refuses the same requests but still shows its forms and buttons.
- A page of your own learns of it from `Session.ReadOnly()`.
- `console.SignIn` with the same `Config` asks for a token that only reads.

## Match your app

- **Theme:** the views take colours, radii and type from your app's theme.
- **Language:** they show English, or Simplified Chinese when your app has a `zh-Hans` catalog and the user's language calls for it. For another language, add the messages to [your own catalog](https://nsgo.dev/docs/localization/) under the package's import path, such as `github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales`.
- **Phones:** call `ui.SetAdapt(cx, ui.Adapt{Touch: ui.TouchAuto, Compact: ui.CompactAuto})` in your root view, as Flaredeck does, for controls that fit fingers and small windows.
- **Refreshing:** a finger that pulls a page down reads it again, and so does coming back to your app after three minutes or more, unless a dialog, a selection or something not saved is in the way.
- **Files and sharing:** a CSV export opens the system's save dialog, and on phones a link opens its share sheet. Neither needs anything from your app.
- **Notifications:** `console.View.OnEnded` hears as a deployment, a build, the encoding of a video, an upload, an import, an export, a crawl or a scan ends, and as a tunnel goes down, for your app to show a notification. It is called whether or not your window is in front. `Selected` and `Account` lead to the place.
- **Keyboard:** the views bind [shortcuts](flaredeck.md#keyboard-shortcuts) for refresh, find, new and back, and the console those of its first nine services and ⌘K or Ctrl+K for its [finder](flaredeck.md#find-anything). An item of your application menu with the same shortcut gets the key instead. `console.ServiceShortcut` is the key of a service, for a menu that lists them.

## Ask for the credentials

`console.SignIn` is Flaredeck's sign-in page. It opens Cloudflare's token form with the permissions of your services filled in, for changing things or for reading alone, tries the credentials, and hands them over once they reach an account:

```go
console.SignIn{
	Name: "My app",
	Done: func(s *session.Session, c session.Credentials) { /* keep c in the keychain, show s */ },
}
```

| Field | Purpose |
| --- | --- |
| `Name` | The name the token gets on Cloudflare's page |
| `Services` | Those whose permissions the form is asked for, `console.Services()` when nil. Give it what you give `console.View`, so that a token can do no more than your app needs |
| `Done` | Takes the session and its credentials, required |
| `Config` | The session's, for an HTTP client or address of your own |
| `Demo` | Adds a button for looking around with sample data, such as `cftest.Demo().Session()` |
| `TokenOnly` | Leaves out the global API key |

`console.TokenURL(name, services, readOnly)` is the form's address, for a sign-in page of your own. [Permissions](signing-in.md#permissions) lists what each service asks for. Cloudflare's form drops a key it does not know without a word: take those of your own services from [its list](https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/#permission-reference).

## Keep the credentials

The views write nothing to disk. What they loaded stays in memory for as long as `console.View` or the single view shows. Where the token lives is up to your app. `Scope.Secrets()` of NSGo reaches the system's keychain. A `session.Session` never changes: to sign in as someone else, make another and show a new view with it.
