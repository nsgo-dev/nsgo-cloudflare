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
  <a href="https://nsgo.dev/cloudflare/"><img alt="Website" src="https://img.shields.io/badge/Website-nsgo.dev%2Fcloudflare-0969da"></a>
  <a href="https://nsgo.dev/cloudflare/docs/"><img alt="Docs" src="https://img.shields.io/badge/docs-nsgo.dev%2Fcloudflare-0969da"></a>
  <a href="https://nsgo.dev/sponsors/"><img alt="Sponsors" src="https://img.shields.io/badge/Sponsors-nsgo.dev-ea4aaa?logo=githubsponsors&logoColor=white"></a>
</p>

<p align="center">
  Cloudflare's services as native views and Go clients for <a href="https://github.com/nsgo-dev/nsgo">NSGo</a> apps, and Flaredeck, the app made of them.
</p>

<p align="center">
  <img src="https://sugi.moe/fef7a4aaadcaa7b8.png" width="860" alt="Flaredeck showing the Workers of an account">
</p>

## What it covers

A page that sums up the account; domains and their registration, DNS, email, rules, the firewall, waiting rooms and Web Analytics; Workers, Durable Objects, Workflows, Containers, Pages, Queues, K2, Flagship and Browser Run; R2, D1, KV, Hyperdrive, Vectorize, Analytics Engine, Pipelines and Secrets Store; Workers AI, AI Gateway and AI Search; Images, Stream and Realtime; Access, Gateway, devices, tunnels, Workers VPC, Turnstile, lists, bulk redirects, security insights and the URL Scanner; the account, your profile, members, API tokens, the audit log, Logpush, notifications and billing. Each service is a package under `services/` with a `Client` and a `View`, and an app links only those it imports. [Services](docs/public/en/services.md) says what each does.

## Flaredeck

A Cloudflare client for macOS, Windows, Linux, iOS and Android, in English and Simplified Chinese. There are no installers yet, so build it with [Go](https://go.dev/dl/) 1.27.5 or later:

```sh
git clone https://github.com/nsgo-dev/nsgo-cloudflare
cd nsgo-cloudflare/apps/flaredeck
go tool nsgo dev
```

"Look around with sample data" needs no account. For your own, [sign in](docs/public/en/signing-in.md) with an API token.

## In your own app

```sh
go get github.com/nsgo-dev/nsgo-cloudflare
```

One service as a page, or the whole console:

```go
s := session.New(session.Credentials{Token: token}, session.Config{})

dns.View{Session: s, ZoneID: zoneID, ZoneName: "example.com"}
console.View{Session: s}
```

Without a UI, the same package has a client:

```go
records, err := dns.NewClient(s).List(ctx, zoneID)
```

## Documentation

- Flaredeck: [build and run](docs/public/en/flaredeck.md), [signing in](docs/public/en/signing-in.md)
- Go packages: [embedding views](docs/public/en/embedding.md), [clients without a UI](docs/public/en/clients.md), [testing without an account](docs/public/en/testing.md)
- [Limits](docs/public/en/limits.md): what is not released, no web build, what stays in Cloudflare's dashboard

## Contributing

[AGENTS.md](AGENTS.md) has the rules and the shape of a service, [ARCHITECTURE.md](docs/ARCHITECTURE.md) how the parts fit, [DESIGN.md](DESIGN.md) how they look.

## License

[Apache-2.0](LICENSE). Not made or endorsed by Cloudflare; Cloudflare's names and marks are its own.
