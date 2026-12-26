---
title: Services
description: The Cloudflare services covered, the package of each, and what its client and view do.
group: Overview
order: 2
---

Every package below is `github.com/nsgo-dev/nsgo-cloudflare/services/<package>`, and has a `Client` and a `View`. An app links only the services it imports. What a service leaves to Cloudflare's dashboard is under [Limits](limits.md#left-to-cloudflares-dashboard).

## Services of an account

These stand in the console's sidebar in this order. A package's name is also its ID there.

| Section | Package | Covers |
| --- | --- | --- |
| | `home` | The account at a glance: requests and errors of Workers and websites in the last 24 hours, websites that are not active, tunnels that lost connections and projects whose latest deployment failed, each leading to its place |
| Domains | `zones` | Websites: status, plan with the prices of the others, traffic with its top countries, status codes, paths, hosts, browsers and content types, the AI crawlers that visit, cache, SSL/TLS with HSTS, edge certificates and your own ones, origin and client certificates made on your device, security settings, speed and network settings with Automatic Platform Optimization for WordPress, speed tests of its pages with their score over time, health checks of its servers |
| | `registrar` | Domains registered with Cloudflare: expiry, auto-renew, transfer lock, contacts; finding others and registering them |
| | `webanalytics` | Web Analytics: sites and their snippets, rules, visits, page views, top pages, countries, referrers, browsers, Core Web Vitals |
| Compute | `workers` | Scripts, versions with their own URLs, uploading one without deploying it, gradual deployments and rollback, previews with their deployments, bindings, variables and secrets, `.env` import, runtime settings, cron triggers and their past runs, domains and routes, the account's workers.dev name, requiring sign-in with Access, metrics of a day, a week or 30 days with how the runs ended, the account's requests against the free daily limit, live and stored logs, recording of logs and traces, the destinations they are exported to, tail Workers and Workers Logpush, dispatch namespaces of Workers for Platforms with their scripts, Workers Builds with their logs, settings and variables, editing the code of a single module and publishing it, publishing code with static assets |
| | `durableobjects` | Namespaces, objects, an SQL console, export, metrics |
| | `workflows` | Workflows and what their versions do, instances step by step or several at once, retention, events, metrics |
| | `containers` | Container applications with their health and how many instances run, the instances, versions and rollouts of each, the limit of instances, the images in Cloudflare's registry |
| | `pages` | Projects, deployments with their build logs and the live logs of their Functions, a folder deployed by upload, domains, variables, bindings and runtime of Functions, build and Git settings |
| | `queues` | Queues, consumers, messages, event subscriptions, metrics |
| | `k2` | K2 streams: who may write to them, how long they keep records, their subscriptions and how far behind each is |
| | `flagship` | Flagship: apps and their feature flags, turning them on and off, variants, targeting rules with percentages, what a flag comes to for someone, its history |
| | `browser` | Browser Run: the browser sessions of the account and closing one, a page as a screenshot, PDF, Markdown, HTML or list of links, crawls of whole sites with their progress and pages |
| Storage | `r2` | Buckets, an object browser, uploading files and whole folders, public and temporary links, access keys for the S3 API, public access, CORS, lifecycle and lock rules, event notifications to a queue, Basin Catalog with its namespaces and tables, moving objects from other stores with Super Slurper and Sippy, metrics |
| | `d1` | Databases, tables and their columns, a row browser with filters, an SQL console, metrics, the statements that take the most and recommended indexes, import and export of SQL files, migrations, time travel, read replication, restoring a deleted database for 7 days |
| | `kv` | Namespaces, keys and values, metrics, import and export in the JSON of `wrangler kv bulk put` |
| | `hyperdrive` | Database configurations: connection, TLS with certificates to upload, caching |
| | `vectorize` | Indexes, vectors, queries, metadata indexes |
| | `analyticsengine` | Datasets of Workers Analytics Engine, and SQL on their data points with examples, whose rows go to CSV |
| | `pipelines` | Pipelines with their SQL, the streams they read and the sinks they write to, R2 buckets or tables of Basin Catalog |
| | `secretsstore` | Secrets that Workers and other services share: who may use them, new values, copies |
| AI | `workersai` | The model catalogue and a playground: chat, with pictures for models that see, making pictures, asking about one and finding things in it, speech from text and text from speech, translation, classification and embeddings |
| | `aigateway` | Gateways, their settings such as guardrails and retries, their provider keys, custom providers, their dynamic routes with their versions, their logs, those in Workers Logs among them, which can be deleted and their answers rated outside Workers Logs, and their requests, tokens, cost, errors and cache rate |
| | `aisearch` | Instances made from a bucket or a website, their syncs and items, and a playground |
| Media | `images` | Images stored in Cloudflare Images with their addresses, metadata and privacy, upload from files and from the web, variants, how many the account may store |
| | `stream` | Videos in Cloudflare Stream with their status, addresses and embed code, who may watch them, signed addresses, captions and downloads, upload from a file or an address, live inputs with their keys, the minutes stored |
| | `realtime` | Realtime: SFU apps and TURN keys, with the secret of a new one shown once |
| Network and security | `access` | Applications, policies and a test of them, groups, login methods, service tokens, users with their sessions and seats, the login log, the session duration and the login page |
| | `gateway` | DNS policies and their order, network and HTTP policies to switch, DNS locations, lists, DNS queries over time and by domain, decision and policy |
| | `devices` | Devices with the client, whose they are, revoking one, client profiles with split tunnels and local domains |
| | `tunnels` | Cloudflare Tunnel: status, hostnames with their DNS records and origin settings, private routes and virtual networks, connectors and their live logs, tokens |
| | `vpc` | Workers VPC: the private hosts that Workers and Hyperdrive reach through a tunnel, with their ports, DNS servers and TLS |
| | `turnstile` | Widgets, their secrets and how many challenges were solved |
| | `lists` | Lists of IP addresses, hostnames, AS numbers and redirects, CSV import, bulk redirects |
| | `securitycenter` | Security insights by severity, what each concerns and what to do, archiving and restoring |
| | `urlscanner` | URL Scanner: scanning a web address, unlisted or public, the scans made with your credentials, and what each found: the verdict, a screenshot, where the address led, certificates and every request of the page |
| Manage account | `account` | The account's name, abuse contact and two-factor rule; your profile, the accounts you are in, invitations to you |
| | `members` | People in the account, their roles, invitations |
| | `tokens` | API tokens of the user and the account, made from scratch or from Cloudflare's templates |
| | `audit` | Who changed what in the account, and what it was before; filters by actor, action, website, result, product and resource; export as CSV or JSON |
| | `logpush` | Logpush jobs of the account and of each website: what they send and where, their last success and last failure, turning them on and off, new ones to R2 or an HTTPS address |
| | `notifications` | What Cloudflare tells people about and whom, webhooks, PagerDuty services, what was sent |
| | `billing` | Usage and its cost by product and day, spend limits and budget alerts, subscriptions, billing history |

Publishing a Worker of several modules or with static assets is the client's alone ([Publish a Worker](clients.md#publish-a-worker)). The view creates one from a single file, and uploads another version of one the same way.

## Services of a website

In the console, these open from a website's page:

| Package | Covers |
| --- | --- |
| `dns` | DNS records of every type with their tags, several changed or deleted at once, a scan for those the domain has elsewhere, DNS queries over time by name, type and answer, DNSSEC, DNS settings, zone file import and export |
| `email` | Email Routing: rules, destination addresses, the catch-all, DNS records, and activity: messages by outcome over time and one by one. Email Sending: sending domains with their DNS records, suppressed addresses, a test message. Authentication: the SPF and DMARC records with a form for each, a check of the SPF record, and whether Cloudflare gets the DMARC reports |
| `rules` | Redirects, URL rewrites, headers, cache, configuration, origin and compression rules and custom errors, each with templates to start from, error pages, snippets, Cloud Connector, managed transforms, URL normalization, page rules, tracing which rules a request meets |
| `firewall` | WAF custom rules with templates to start from, IP access rules, rate limiting rules, managed rules: which rulesets run, OWASP sensitivity, changes to single rules, exceptions, leaked password detection, how sensitive the HTTP DDoS protection is; bot settings, the security.txt, the scripts visitors' browsers load, security events with filters and top addresses, countries, paths, hosts and rules |
| `loadbalancing` | Load balancers of a website with their pools in order; pools of servers with their health, switched off and on one by one; monitors |
| `customhostnames` | Custom hostnames of Cloudflare for SaaS with their state, certificate and the records their owners add, the fallback origin |
| `zaraz` | Third-party tools that Zaraz loads, with a switch each; triggers and variables; publishing, the published versions with going back to one, export |
| `waitingrooms` | Waiting rooms: where visitors queue, how many get in, turning one on and off and having everybody wait |
| `logpush` | The website's Logpush jobs, called **Log delivery** there |

Package `zones` also has a website's own pages as views: `ZoneView`, `Caching`, `SSL`, `Security`, `Speed`, `SpeedTests`, `HealthChecks` and `Crawlers`.
