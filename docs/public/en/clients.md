---
title: Clients without a UI
description: List, change and publish things on Cloudflare from a Go program, handle failures, and call what a client lacks.
group: Go packages
order: 7
---

Every service has a `Client` with plain Go types, on Cloudflare's official Go SDK. This program lists the websites of every account a token reaches:

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/nsgo-dev/nsgo-cloudflare/services/zones"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

func main() {
	ctx := context.Background()
	s := session.New(session.Credentials{Token: os.Getenv("CLOUDFLARE_API_TOKEN")}, session.Config{})
	accounts, err := s.Accounts(ctx)
	if err != nil {
		log.Fatal(session.Message(err))
	}
	for _, account := range accounts {
		list, err := zones.NewClient(s).List(ctx, account.ID)
		if err != nil {
			log.Fatal(session.Message(err))
		}
		for _, zone := range list {
			fmt.Println(account.Name, zone.ID, zone.Name)
		}
	}
}
```

A program that uses only clients links no views, and builds with `CGO_ENABLED=0`. [`examples/cli`](../../../examples/cli/main.go) prints the DNS records of a zone.

Add the module with `go get github.com/nsgo-dev/nsgo-cloudflare`. The methods of each package are in its source, or `go doc github.com/nsgo-dev/nsgo-cloudflare/services/dns Client`.

## Find the IDs

Methods take the ID of an account or of a zone, which is a website. The program above prints the zones'. `Session.Accounts` returns the accounts' IDs with their names.

The clients of `workersai` and `aigateway` are for one account, so `NewClient` takes its ID: `workersai.NewClient(s, accountID)`.

## Read a long list

Most lists come whole. Those that can be very long, such as the keys of KV or the objects of R2, come in pages with a cursor for the next one:

```go
func printKeys(ctx context.Context, s *session.Session, accountID, namespaceID string) error {
	client, query := kv.NewClient(s), kv.Query{Prefix: "user:"}
	for {
		page, err := client.List(ctx, accountID, namespaceID, query)
		if err != nil {
			return err
		}
		for _, key := range page.Keys {
			fmt.Println(key.Name)
		}
		if page.Cursor == "" {
			return nil
		}
		query.Cursor = page.Cursor
	}
}
```

[The same as an example that runs](../../../services/kv/example_test.go) counts the keys of the sample account.

## Change something

Many updates take a function. The client reads the thing again, has the function edit it and saves the result, so changes made elsewhere in the meantime stay:

```go
func pointTo(ctx context.Context, s *session.Session, zoneID, recordID, address string) error {
	_, err := dns.NewClient(s).Update(ctx, zoneID, recordID, func(r *dns.Record) error {
		r.Content = address
		return nil
	})
	return err
}
```

An error from the function saves nothing.

## Handle failures

`session.Message(err)` is what Cloudflare said, fit to show. `session.KindOf(err)` is what it means:

| Kind | Meaning |
| --- | --- |
| `KindSignedOut` | Cloudflare does not take the credentials. Some services answer a missing permission this way too, with the code `session.CodeAuthentication`. |
| `KindForbidden` | The credentials lack the permission |
| `KindNotFound` | There is no such thing |
| `KindRateLimited` | Too many requests |
| `KindReadOnly` | The session [only reads](#only-read), so the request was not sent |
| `KindOffline` | No answer came |
| `KindCanceled` | Your context was canceled |
| `KindOther` | Anything else, which the message says best |

`session.AsAPIError(err)` gives the status, Cloudflare's error codes, how long it asks to wait (`RetryAfter`), and the Ray ID, which its support asks for. Deleting what is already gone is not a failure.

A read that meets 502, 503, 504 or a broken connection is sent again, twice at most.

## Stay under the rate limit

Cloudflare takes [1,200 requests in five minutes](https://developers.cloudflare.com/fundamentals/api/reference/limits/) from a user, and refuses all of them for the next five once there are more. The dashboard and all of the user's tokens count together. A program that goes through many websites can wait its turn instead:

```go
s := session.New(credentials, session.Config{Pace: &session.Pace{}})
```

- A `Pace` starts at most 1,000 requests in any five minutes, which leaves some for the dashboard, or as many as its `Requests` says. One past that waits, or ends with its context.
- Give the sessions of one user the same `Pace`. It does not know of requests that other programs send.
- GraphQL queries, purges of the cache, rulesets and lists have [limits of their own](https://developers.cloudflare.com/fundamentals/api/reference/limits/), which a `Pace` does not count.

## Publish a Worker

`Publish` uploads a script and its static assets and gives it all the traffic, as `wrangler deploy` does. Bundle the modules beforehand if they need it:

```go
func publish(ctx context.Context, s *session.Session, accountID string, source, auth []byte) error {
	client := workers.NewClient(s)
	err := client.Publish(ctx, accountID, workers.Upload{
		Name: "my-site", File: "index.js", Source: source,
		Modules: []workers.Module{{Name: "lib/auth.js", Content: auth}},
		Assets:  &workers.Assets{Files: os.DirFS("dist"), Binding: "ASSETS"},
	})
	if err != nil {
		return err
	}
	on := true
	_, err = client.SetWorkersDev(ctx, accountID, "my-site", &on, nil)
	return err
}
```

- A new script has no address until `SetWorkersDev`, `AttachDomain` or `AddRoute` gives it one.
- Publishing again uploads only the files that changed, and keeps the Worker's secrets, bindings, triggers and settings.
- `Create` does the same for a new script, and fails with `workers.ErrExists` rather than replace one.
- `UploadVersion` uploads a version that takes no traffic until `Deploy` gives it some. With `KeepAssets` it serves the files of the newest version.
- `EditableCode` returns the code of a Worker of a single JavaScript module with the version it is of, and `PublishCode` gives changed code all the traffic. It fails with `ErrVersionChanged` when another version was uploaded or deployed meanwhile.
- For static assets alone, leave out `File`, `Source` and `Modules`.
- Everything in `Files` becomes public, dotfiles included, unless `Assets.Ignore` leaves it out. With an `.assetsignore` or a `_worker.js` at the top, `Ignore` is required.
- For a single-page app, set `Assets.NotFoundHandling` to `"single-page-application"`.

## Upload a folder to R2

`UploadFolder` stores the files of a folder in a bucket, each under `Prefix` and its path in the folder:

```go
func upload(ctx context.Context, s *session.Session, accountID string) error {
	folder := os.DirFS("dist")
	found, err := r2.ReadFolder(ctx, folder)
	if err != nil {
		return err
	}
	return r2.NewClient(s).UploadFolder(ctx, accountID, r2.Ref{Name: "acme-assets"}, r2.FolderUpload{Folder: folder, Files: found.Files, Prefix: "site/"})
}
```

- `ReadFolder` finds the files. `TooLarge` has those over the 300 MB that one request takes, and `Links` the symbolic links, which it does not follow. It leaves out `.DS_Store`.
- `Taken` returns the files whose keys the bucket has already. `UploadFolder` replaces them.
- After a file that fails it goes on with the others, and returns a `*r2.FolderError` with those that did. Give them to it again as `Files`.
- Each file is a request, so give the session of a large folder [a `Pace`](#stay-under-the-rate-limit).

## Follow a live log or an answer

`workers.Client.Tail`, `pages.Client.Tail`, `tunnels.Client.Logs` and the `Chat` and `Stream` methods of `workersai` return sequences to range over. Breaking the loop ends the request:

```go
func follow(ctx context.Context, s *session.Session, accountID string) error {
	for event, err := range workers.NewClient(s).Tail(ctx, accountID, "my-site", nil) {
		if err != nil {
			return err
		}
		fmt.Println(event.Method, event.URL, event.Outcome)
	}
	return nil
}
```

## Call what a client lacks

- `s.JSON` sends and reads JSON, `s.Do` gives the raw answer, and `s.GraphQL` queries the analytics.
- `s.Options()` makes any service of Cloudflare's SDK send requests as the session. The SDK repeats a request whose answer was lost, so give creations `session.Once()`.

```go
func developmentMode(ctx context.Context, s *session.Session, zoneID string) (string, error) {
	var setting struct{ Value string }
	err := s.JSON(ctx, "GET", "zones/"+zoneID+"/settings/development_mode", nil, nil, &setting)
	return setting.Value, err
}
```

[An example that runs](../../../session/example_test.go) asks the analytics for a website's requests by day.

## Change how requests are sent

`session.Config` has `HTTPClient` for your own transport (`session.Transport` is the usual one with a proxy of your choice), `BaseURL` for a proxy in front of the API, `Options` for every request of the SDK, `Pace` for [the rate limit](#stay-under-the-rate-limit), `ReadOnly` for [a program that only looks](#only-read), and `OnRequest` for [a log](#log-the-requests). A session never changes once made, so goroutines can share it.

### Only read

With `ReadOnly`, a request that may change something fails with `session.ErrReadOnly` before it leaves, whatever the credentials could do:

```go
s := session.New(credentials, session.Config{ReadOnly: true})
```

- GraphQL queries, searches of Vectorize and of Workers' logs, KV's reads of many keys, looks into a queue, a Worker's live log, a domain's price and the SQL of Analytics Engine go out, although they are sent as POST.
- SQL for D1 and Durable Objects goes out when every statement is a `SELECT`, a `WITH` or an `EXPLAIN` of one, or a `PRAGMA` that describes a table.
- Running a model and searching with AI Search do not, since they may be billed. Nor does the live log of a tunnel, which first asks for a token that could do more.
- `HTTPClient()` returns the client itself, which `ReadOnly` does not guard.

### Log the requests

`OnRequest` hears of every request, those of the SDK and of the views included:

```go
s := session.New(credentials, session.Config{OnRequest: func(r session.Request) {
	slog.Info("cloudflare", "method", r.Method, "path", r.Path, "status", r.Status, "took", r.Duration, "ray", r.RayID)
}})
```

- It gets no header, query or body, so no credential or secret reaches it. A path has IDs in it, and names such as a KV key's.
- `Status` is 0 when no answer came, and `Code` is Cloudflare's own for why it refused.
- It runs on the goroutine that sent the request. In a view, bring what it hears to the engine's goroutine with `Scope.Post` before you touch a signal.
- Live logs and files that go to or come from an address Cloudflare signed do not pass it.
