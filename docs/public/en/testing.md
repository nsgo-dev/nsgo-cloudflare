---
title: Testing without an account
description: Test views and clients against cftest, Cloudflare's API in memory with sample data for every service.
group: Go packages
order: 8
---

`cftest.Demo()` is a made-up Cloudflare account in memory. Its session works with every client and view, and what a test creates shows up in the next list:

```go
package main

import (
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nsgo-dev/nsgo-cloudflare/cftest"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns"
)

func TestMain(m *testing.M) { nsgotest.Main(m) }

func TestRecords(t *testing.T) {
	fake := cftest.Demo()
	_, err := dns.NewClient(fake.Session()).Create(t.Context(), cftest.ZoneID, dns.Record{Type: "A", Name: "new.example.com", Content: "192.0.2.77"})
	if err != nil {
		t.Fatal(err)
	}
	app := nsgotest.Start(t, func(*core.Scope) core.Node {
		return dns.View{Session: fake.Session(), ZoneID: cftest.ZoneID, ZoneName: "example.com"}
	}, nsgotest.Size(900, 700))
	app.WaitFor("text:192.0.2.77", 5*time.Second)
}
```

Run it with `go tool nsgo test`, or `go test`. [NSGo's testing guide](https://nsgo.dev/docs/testing/) covers pressing, typing, screenshots and real windows. A test of clients alone needs no `nsgotest`.

`cftest.AccountID` and `cftest.ZoneID` name the first account and its zone `example.com`. Each `Demo()` starts afresh.

## Change one answer

`Handle` replaces what answers a method and a path, here to see a refusal:

```go
func TestRefused(t *testing.T) {
	fake := cftest.Demo()
	fake.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
		return cftest.Refuse(403, 9109, "Unauthorized to access requested resource")
	})
	_, err := dns.NewClient(fake.Session()).List(t.Context(), cftest.ZoneID)
	if session.KindOf(err) != session.KindForbidden {
		t.Fatal(err)
	}
}
```

Patterns are those of `net/http`, relative to the API's base. A handler returns one of these:

| Answer | What it is |
| --- | --- |
| `cftest.Result(v)` | `v` in the API's envelope |
| `cftest.Page(r, items)` | The page of `items` the request asks for |
| `cftest.Raw(contentType, body)` | `body` as it is, as for a file |
| `cftest.Refuse(status, code, message)` | An error of Cloudflare's |

`r.Decode(&v)` reads the request's JSON, and `r.PathValue("zone")` a wildcard. `HandleGraphQL` answers the analytics queries that name a dataset.

## Check what was sent

`fake.Requests()` lists the requests so far, such as `GET /zones/…/dns_records?per_page=…`.

## Start from nothing

`cftest.New()` is a server without data, for a test that says every answer itself. A path nobody handles answers 404.

## Offer a demo in your app

`cftest` opens no port and links no server, so an app can ship it: show the console with `cftest.Demo().Session()`, as Flaredeck does for its sample data.
