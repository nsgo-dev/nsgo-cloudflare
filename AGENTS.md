# nsgo-cloudflare

A Cloudflare client in Go, on [NSGo](https://github.com/nsgo-dev/nsgo): packages others embed in their own apps, and Flaredeck, the app made of them. Read `docs/ARCHITECTURE.md` first, and NSGo's own guide before writing a view: `$(go list -m -f '{{.Dir}}' github.com/nsgo-dev/nsgo)/skills/nsgo/SKILL.md` with its `references/`.

## Layout

- `services/<name>`: one package per service (`services/dns`, `services/zones`, …). `api.go` has a `Client` with plain structs and works without a UI. `view.go` has the `View`. `locales/` has its words.
- `session`: credentials, requests, errors. No UI, no NSGo.
- `console`: all services as one view, with a sidebar, and the sign-in page.
- `apps/flaredeck`: the app: keychain, menu, theme.
- `cftest`: Cloudflare's API in memory, for tests and the app's demo.
- `internal/kit`: what the services' views share. `internal/live`: the checks on a real account.
- `examples`: a command-line program, an app with the console in it, and a service of an app's own. `docs`: how the parts fit, and the README in Chinese. `docs/public/<lang>`: the guides nsgo.dev serves, with the same pages and facts in each language; a change to what they say updates them.
- `assets`: the icon, `AppIcon.icon`, and `icon.png`, exported from it with Icon Composer's `ictool` whenever it changes. `.github/banner`: the READMEs' banners.

Nothing else goes to the top: a new service is a directory in `services`, and what only services share goes to `internal`.

## A service

`services/dns` is the model: copy its shape.

- `api.go`: `type Client struct`, `NewClient(s *session.Session) *Client`. Methods take a context and the account's or zone's ID, and return plain structs of this package; no SDK type in an exported signature. Use the per-service constructors of `github.com/cloudflare/cloudflare-go/v7` (`cfdns.NewRecordService(s.Options()...)`), with `sdk.String`, `Int`, `Float` and `Bool` of `internal/sdk` for fields, and `p.Status.Value, p.Status.Present = cfzones.ZoneListParamsStatusActive, true` for one of another type. Never import the SDK's root package, which links every service of Cloudflare into the app: CI refuses it. Where the SDK lacks something or gets it wrong, call `s.JSON`, `s.Do` or `s.GraphQL`. Read every page of a list, or offer the next one: never show the first page as if it were all. Give creations and rotations `session.Once()`, and return `session.Gone(err)` from a deletion.
- `view.go`: `type View struct { Session *session.Session; AccountID string }`, or `ZoneID, ZoneName, Back` for a zone's. `Render` is `kit.Root(cx, v.build)`. Pages that open pages use `base.NewNav` and `base.Stack`, with `kit.Page{…}.Screen(cx)` for each; a single page uses `kit.Single`.
- `cftest/<service>.go`: `func init() { services = append(services, xData) }`, answering what the client calls with a small, believable account: names like `acme-api`, `example.com`, addresses from the documentation ranges, times near `demoTime`. State changes stick, and refusals use the messages Cloudflare gives.
- Tests: `<service>_test.go`, or `api_test.go` for the client and `view_test.go` for the view once it grows long. The client against the fake, each main flow of the view, an error state, a phone's width, and `TestLook`, which saves screenshots on a platform run.

## Views

- A component runs once. Read signals inside `*Func` props, `core.Show`, `core.Dynamic` and `core.Each`, and touch them only on the engine's goroutine: `kit.Task` and `core.NewResource` bring results back to it.
- Start with what `kit` has: `Page`, `Table`, `Async`, `Form`, `Confirm`, `Task`, `Bar`, `Search`, `Value`, `Blank`, `More`. Then `ui`, then `base`.
- What leaving a page would lose is `kit.Page.Unsaved`, `kit.Form.Unsaved` or `kit.Hold`, so that the user is asked.
- Deleting asks first; what takes data with it (a bucket, a database, a namespace, a script) makes the user type its name.
- A failed action says what Cloudflare said, where the user is looking: `kit.Form` and `kit.Confirm` do, `kit.Task.Run` shows a toast.
- Colours come from the theme (`core.ColorText`, `ui.ColorLine`, …), never from literals: these views stand in other people's apps.
- Words come from `locales/` in English and Simplified Chinese, short, without explaining what the layout already shows. After changing them run `NSGO_NO_DELEGATE=1 go tool nsgo i18n` in that directory.
- Every control has a label for a screen reader, and a `TestID` when a test needs it.
- It works at 360 points wide and with touch: one column, nothing under the thumb that only a hover shows.
- No secret reaches a log, an error, a file or `cx.Storage()`. A value Cloudflare shows once (a new secret or token) is shown to the user once, with a copy button.

## Rules

- Dependencies: NSGo, `cloudflare-go/v7`, `coder/websocket` and `golang.org/x/net`. Ask before adding one.
- A problem in NSGo is fixed in NSGo, not worked around here.
- Comments say what the code cannot, in English, each paragraph on one line. No TODO.
- Before a pull request: `gofmt -l .`, `go vet ./...`, `go test ./...`.
