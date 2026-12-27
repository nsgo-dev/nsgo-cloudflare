# Architecture

```
apps/flaredeck      keychain, menu, theme
      │
   console          sign-in; sidebar + account + the selected service
      │
services/
  home   zones dns email rules firewall loadbalancing customhostnames zaraz waitingrooms webanalytics registrar   workers durableobjects workflows containers pages queues k2 flagship browser
  r2 d1 kv hyperdrive vectorize analyticsengine pipelines secretsstore   workersai aigateway aisearch   images stream realtime   access gateway devices tunnels vpc turnstile lists securitycenter urlscanner
  account members tokens audit logpush notifications billing
  │   view.go  ── internal/kit   pages, tables, dialogs, loading and failure
  │   api.go
  └── session       credentials, requests, errors        cftest  the API in memory
        │
   cloudflare-go/v7 + net/http
```

## Three ways in

1. A program without a UI uses a service's `Client` with a `session.Session`. `api.go` imports no UI package, and the linker drops the views a program does not reach: `examples/cli` links none of the system's UI libraries and builds without cgo. That is why a service's client and view are one package and not two.
2. An app shows one service's `View` in a page of its own. It is a `core.Node` that fills what holds it, brings its own words, and follows the app's theme and language.
3. An app shows `console.View`, with all services, some of them, or its own among them.

## Session

`session.New` signs requests with an API token or an email and global key. A service's client gives `Session.Options()` to the SDK's per-service constructors; the SDK's root client, which reads the environment, is never made. `Do`, `JSON` and `GraphQL` cover what the SDK does not: streams, raw bodies, analytics. `Credential` says what the session signs with, as Cloudflare knows it. `KindOf` and `Message` turn either's errors into what a user can act on.

The library stores nothing. Flaredeck keeps the credentials in the system's keychain through `Scope.Secrets`, and the last account and place, what the user pinned or opened lately, as names and IDs by sign-in, and what the settings choose in `Scope.Storage`, beside the list of its sign-ins: each has the name of its keychain entry and what Cloudflare calls it, and never the credentials. The widget reads the last numbers from a file of the app's and gets no credentials. A proxy of the settings has its address in the storage too, and its user name and password in the keychain.

## Views

A view's `Render` calls `kit.Root`, which adds toasts and builds the view again when the language changes, once no dialog is open and no page has anything unsaved. Reads are `core.Resource`s and writes `kit.Task`s: both work on goroutines and come back on the engine's, and both end with their scope, so that leaving a page cancels its requests. A dialog closed while its request goes gives that request up. A list or an item that a user comes back to is `kit.NewResource`: what its session read before is there from the start while it is read again. The console holds these answers in memory, a hundred of them at most, and nothing else does. `Session.Writes` tells whether a request that may change something was sent since, and then none of them is used: a deletion in one service can show in another. When Cloudflare cannot be reached, `kit.Async` keeps such an answer under a line with its age. A plain `core.Resource` has no known age, so there the failure takes its place, as it does for a refusal. What holds a secret, or is edited as a whole, stays a `core.Resource`. `kit.Refresh`, `kit.Search` and `kit.New` bind their shortcuts where they show, and `kit.Commands` has the page in front answer an app's menu. The same `Refresh` is what a pull on a touch screen runs, and what the page in front runs by itself when the user comes back after a while: `kit.Steady` holds that back for a selection, and `kit.Hold` for what is not saved. `kit.Column.Compare` lets a list be sorted, which is for one whose rows are all there: sorting what has loaded of a longer one would mislead. `kit.ExportItem` saves such a list as CSV, and `kit.Export` one that comes in pages. Nothing else reads on a clock except a page that shows a deployment, a build or a run going on, and one with tunnels while the user is away and the app wants to hear of ends. A playground of Workers AI belongs to its view rather than to its page, since nothing else keeps its answers.

A console gives each service a `kit.Grant`: the permissions it uses, by which `kit.Failure` says what a refused page needs, and a way to hear that nothing of the service showed but a refusal, which the sidebar marks. Nothing is asked for to find that out.

What takes long says that it ended by `kit.Tell`: a page that follows a deployment, or the `Ends` of a `kit.Task` or a `kit.Form`. The console hands it to its app, which knows whether the user is there to see it.

`kit.ProvideLeave` lets a console in one column give the first page of any service a way back to the sidebar, by a button and the system's back, without the service knowing about consoles. An app's own service gets the same from `console.Page`, or from `console.Back` for a title bar of its own.

Work that leaving would lose holds the console: a page with unsaved fields (`kit.Page.Unsaved`), an upload under way, SQL not yet run. The console asks before it switches the service or the account. A view says so with `kit.Hold`, an app's own with `console.Hold`.

The SDK sends a request again after a conflict, a server error or a lost answer, creations included. `session.Once()` stops that for what must not happen twice, and `session.Gone(err)` takes a deletion that finds nothing as done. A refusal that asks for a wait of more than ten seconds, such as the five minutes after too many requests, is returned at once rather than slept through. `Do`, `JSON` and `GraphQL` repeat only what reads, after 502, 503, 504 and a broken connection.

Every request, each attempt of the SDK's included, passes `Session.exchange` before it leaves, where it waits for its turn with a `Config.Pace`. With `Config.ReadOnly` it goes no further unless `onlyReads` is sure that it changes nothing: a new endpoint that reads by POST belongs in that list. `console.View` tells its views by `kit.ReadOnlyKey`, for `kit.New`, `kit.Form` and `kit.Confirm`; a form that only reads says `Reads`.

## cftest

`cftest.Server` is an `http.RoundTripper` over a `ServeMux`: no port, no server linked into the app. Each service registers its answers and data, GraphQL ones by dataset with `HandleGraphQL`; `Demo` has them all, and is both what the tests run against and the sample account behind Flaredeck's demo.

## Why not the web

NSGo builds for the web, but Cloudflare's API sends no CORS headers, so a page in a browser cannot call it without a proxy that would see the token. Flaredeck is for macOS, Windows, Linux, iOS and Android.
