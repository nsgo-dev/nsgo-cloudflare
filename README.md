<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset=".github/banner/en-dark.webp">
    <img src=".github/banner/en-light.webp" alt="NSGo Cloudflare: Cloudflare's services as native views and Go clients, and Flaredeck, the app made of them" width="100%">
  </picture>
</p>

<p align="center">
  <strong>English</strong> |
  <a href="docs/README.zh-CN.md">简体中文</a>
</p>

<p align="center">
  Cloudflare's services as native views and Go clients for <a href="https://github.com/nsgo-dev/nsgo">NSGo</a> apps, and Flaredeck, the app made of them.
</p>

<p align="center">
  <img src="https://sugi.moe/fef7a4aaadcaa7b8.png" width="860" alt="Flaredeck showing the Workers of an account">
</p>

## What it covers

Each service is a package under `services/`, with a `Client` and a `View`:

| Package | Service |
| --- | --- |
| `zones` | Websites: status, traffic, cache, SSL/TLS, network settings |
| `dns` | DNS records, zone file import and export |
| `email` | Email Routing: rules, destination addresses, the catch-all, DNS records |
| `rules` | Redirects, URL rewrites, headers, cache, configuration, origin and compression rules, managed transforms, page rules |
| `firewall` | WAF custom rules, IP access rules, security events |
| `workers` | Scripts, publishing code with static assets, versions and rollback, secrets, cron triggers, domains, live logs |
| `durableobjects` | Namespaces, objects, an SQL console, export, metrics |
| `workflows` | Workflows, their instances step by step, events |
| `pages` | Projects, deployments and their logs, domains, variables |
| `r2` | Buckets, an object browser, public access, CORS and lifecycle |
| `d1` | Databases, a table browser, an SQL console |
| `kv` | Namespaces, keys and values |
| `hyperdrive` | Database configurations: connection, TLS, caching |
| `vectorize` | Indexes, vectors, queries, metadata indexes |
| `queues` | Queues, consumers, messages |
| `workersai` | The model catalogue and a playground |
| `aigateway` | Gateways and their logs |
| `access` | Applications, policies, groups, service tokens, the login log |
| `tunnels` | Cloudflare Tunnel: status, hostnames, tokens |
| `turnstile` | Widgets and their secrets |
| `tokens` | API tokens of the user and the account |
| `audit` | Who changed what in the account, and what it was before |

Each works alone: an app links only the services it imports.

## Flaredeck

A Cloudflare client for macOS, Windows, Linux, iOS and Android, in English and Simplified Chinese.

```sh
git clone https://github.com/nsgo-dev/nsgo-cloudflare
cd nsgo-cloudflare/apps/flaredeck
go tool nsgo dev
```

Sign in with an [API token](https://dash.cloudflare.com/profile/api-tokens), or an email and global API key. "Create a token" opens Cloudflare's form with the permissions filled in. Take out what you do not use. Changing API tokens takes a token made from the "Create additional tokens" template. The credentials stay in the system's keychain and go to `api.cloudflare.com` alone. Without an account, "Look around with sample data" opens a made-up one that lives in memory.

## In your own app

```sh
go get github.com/nsgo-dev/nsgo-cloudflare
```

One service as a page, `github.com/nsgo-dev/nsgo-cloudflare/services/dns` here:

```go
s := session.New(session.Credentials{Token: token}, session.Config{})

dns.View{Session: s, ZoneID: zoneID, ZoneName: "example.com"}
```

The whole console, or some of it with pages of your own beside:

```go
console.View{Session: s}
console.View{Session: s, Services: append(console.Services(), mine)}
```

A page of your own starts with `console.Page`, whose title bar leads back to the sidebar in a narrow window. `console.Hold` has the console ask before it leaves work your page would lose.

The views follow your app's theme, show English or Simplified Chinese where your app's catalog has that language, and keep nothing on disk: where the token lives is your app's business. [`examples/embed`](examples/embed/main.go) is a whole app.

## Without a UI

Every service has a `Client` with plain types, on Cloudflare's official Go SDK:

```go
records, err := dns.NewClient(s).List(ctx, zoneID)
```

A site goes up as by `wrangler deploy`, its modules bundled beforehand if they need it. Publishing again uploads only the files that changed, and keeps the Worker's secrets and bindings:

```go
err := workers.NewClient(s).Publish(ctx, accountID, workers.Upload{
	Name: "my-site", File: "index.js", Source: source,
	Modules: []workers.Module{{Name: "lib/auth.js", Content: auth}},
	Assets:  &workers.Assets{Files: os.DirFS("dist"), Binding: "ASSETS"},
})
```

`session.KindOf(err)` says what a failure means, and `session.Message(err)` what Cloudflare said. [`examples/cli`](examples/cli/main.go) is a command-line program.

## Tests without an account

`cftest` is Cloudflare's API in memory, with believable data for every service:

```go
fake := cftest.Demo()
fake.Handle("GET /zones/{zone}/dns_records", func(*cftest.Request) cftest.Response {
	return cftest.Refuse(403, 9109, "Unauthorized to access requested resource")
})
view := dns.View{Session: fake.Session(), ZoneID: cftest.ZoneID}
```

## The web

Cloudflare's API does not answer pages in a browser (it sends no CORS headers), so there is no web build.

## Contributing

[AGENTS.md](AGENTS.md) has the rules and the shape of a service, [ARCHITECTURE.md](docs/ARCHITECTURE.md) how the parts fit, [DESIGN.md](DESIGN.md) how they look.

## License

[Apache-2.0](LICENSE). Not made or endorsed by Cloudflare; Cloudflare's names and marks are its own.
