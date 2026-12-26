---
title: Limits
description: What is not released, why there is no web build, what stays in Cloudflare's dashboard, and size limits.
group: Overview
order: 3
---

## Not released yet

- There are no installers and no store versions of Flaredeck. [Build it from source](flaredeck.md).
- The Go module has no tagged version. `go get` takes the latest commit, which requires a nightly of NSGo ([Add the module](embedding.md#add-the-module)).

## Android

Flaredeck builds for Android, but an app built with the NSGo version this repository pins crashes as it opens ([nsgo-dev/nsgo#5671](https://github.com/nsgo-dev/nsgo/issues/5671)). The same goes for your own Android app with these views on that version.

## No web build

Cloudflare's API sends no CORS headers, so a page in a browser cannot call it. The views and Flaredeck are for macOS, Windows, Linux, iOS and Android.

## Left to Cloudflare's dashboard

| Service | What stays there |
| --- | --- |
| Access | Setting up Zero Trust; editing applications other than self-hosted, SaaS and bookmark ones, and login methods other than one-time PIN, Google, GitHub and OpenID Connect, which can be viewed and deleted. The virtual network of a private destination, and the attributes, claims and transformations a SaaS application sends, which are kept as they are; the client secret of one that is there, which Cloudflare shows only when it is made. |
| AI Gateway | Usage from more than 30 days ago, and by what requests give as metadata. Amazon Bedrock's and Google Vertex AI's credentials as provider keys, and limits on a key. Drawing a dynamic route: a chain of fallbacks has a form and any other is edited as JSON. Editing a custom provider, and policies. Data loss prevention, spend limits and OpenTelemetry, which are shown and kept, and settings the page does not have, such as Logpush and zero data retention, which are kept. Deleting the logs a search finds. Moving older logs to Workers Logs. A log there shows as its whole event. |
| AI Search | An instance's settings, such as its models, path filters and pausing, instances of a D1 database, uploading files, and the service token that reading R2 needs, which the dashboard makes with the first instance created there from a bucket. |
| Containers | Deploying and deleting an application, and moving a rollout on or back, which Wrangler does. Images of an application bound to a jurisdiction, which are in a registry of their own. A read-only session does not list images. |
| Devices | Enrollment policies, device posture checks, managed networks, override codes, and settings of a client profile the form has no fields for, which are shown and kept. |
| Billing | Payment methods, the billing address, invoices as files, and changing subscriptions. Usage and its cost are there for pay-as-you-go accounts only, as in the dashboard. Spend limits exist for Workers and Durable Objects only, and Cloudflare does not offer them to every account yet. |
| Browser Run | Opening a page behind a login, or with headers, cookies, scripts or styles of your own; extracting data with AI, scraping single elements and accessibility trees; opening a session and looking into one. A crawl has no patterns, depth or content signals to set. Cloudflare lists no crawls: those started here are remembered on this device for three weeks, and others open by their ID. The Workers Free plan has 10 minutes of browser time and 5 crawls of up to 100 pages a day. |
| Account and profile | Your email address, password and two-factor authentication. Who may use the API. |
| D1 | Turning the recommendation of indexes on or off for the account. |
| Custom hostnames | Turning on Cloudflare for SaaS, which asks for payment details. Wildcards, a chosen authority, certificates of your own, the server name sent to the origin and metadata, which are for the Enterprise plan and stay as they are when a hostname changes here. |
| DNS | Names, comments and tags of several records at once: together they change their proxying, TTL and content. Changing the kind and TTL of the name servers, the SOA record and the DNS mode, which are shown. Single DNS queries, and queries by data center, source or protocol. DNSSEC with several signers, NSEC3 or another provider's signatures. |
| Email Sending | Numbers, activity and previews of sent mail, adding suppressed addresses, and a domain's settings for previews and suppressed recipients. |
| Email Routing | Editing rules with matches or actions the form has no fields for, and activity older than 30 days. Rules from a Worker's Wrangler configuration change there. |
| Email authentication | What the DMARC reports say, by sending service, and DKIM and BIMI records, which are edited as DNS records. |
| Firewall | The page that a blocking rule answers with, which stays as it is, and adding rate limiting rules based on a score, which can be edited. Changes to all managed rules with a tag, managed rules of the whole account, HTTP DDoS protection for single rules, tags and expressions, sensitive data detection, and where to look for leaked passwords in a sign-in of your own; what a website has of these stays as it is. Bot settings for single AI agents, those of Enterprise Bot Management, and what Super Bot Fight Mode left on after a downgrade. |
| Gateway | Adding and editing network and HTTP policies, which are listed and switched on and off. Egress and resolver policies, the identity and device conditions of a DNS policy, its schedule and its expiration, and lists of categories, locations and other things that are picked. Single queries, and numbers for network and HTTP traffic. |
| Home | Numbers of websites after the first 50, and of Pages Functions. A website's errors are the answers with a status of 500 or above, from its hourly numbers. |
| Load balancing | Buying the add-on. Sending requests to pools by region or by a rule, which stays as it is when a load balancer changes here; the weights of pools and their coordinates; load shedding; private servers in a virtual network; session affinity by header; groups of monitors; how health was over time. |
| Zaraz | Adding a tool and changing what it does, triggers, variables, consent and the settings, and turning Preview & Publish on or off, which decides whether changes wait for you to publish them. Switching tools while a variable is a secret: the API takes the settings only whole and leaves the value of a secret out. How many events were used. |
| Hyperdrive | Disabling an uploaded certificate for Hyperdrive and deleting it, and enabling one that was uploaded elsewhere. |
| Images | Signing keys and signed addresses, flexible variants, the blur and the browser's cache time of a variant, which are kept, importing from S3, links for others to upload with, and transformations. Cloudflare's API finds images by creator and metadata; a search by name goes through those loaded so far. |
| Lists | Changing the order of bulk redirect rules. |
| Logpush | Jobs to anything but R2 and an HTTPS address, for which you prove first that the destination is yours. Filters, sampling and the format of a job, and changing one other than turning it on and off. Of a destination only the bucket and its folder show, or the host, since the rest of its address may hold a password. |
| Notifications | Connecting PagerDuty, which asks for consent there, though it can be disconnected here; silencing notifications for a time; headers of a webhook's own. What was sent is kept for 30 days, or 90 on an Enterprise plan. |
| Members | Roles on single domains and user groups, which stay as they are when roles change here. Skipping the invitation email. |
| Pages | Connecting a project to a repository, which happens on Cloudflare's site; building a `functions` folder, which an upload leaves out; more than 20,000 files in an upload; making a binding to a browser or an mTLS certificate, which are shown and deleted; bindings and runtime settings of an environment that a Wrangler file sets, which are shown. A project with a repository is deployed from it, and a folder goes to one without. |
| Pipelines | Changing a stream's HTTP settings, and what a sink writes with. The compression, the folders by date, the size and the interval of a new sink's files, which are Cloudflare's defaults here and shown. A pipeline's SQL cannot be changed once it is made. |
| Queues | Subscribing to events of Access or Stream. Subscriptions to them made elsewhere show here and can be renamed, turned off and deleted. |
| Realtime | RealtimeKit, usage and analytics, and what goes on in a call. The secret of an app or key cannot be changed: make a new one. |
| R2 | Following the symbolic links of a folder that is uploaded, and sending its `.DS_Store` files. Making access keys that belong to a user, or that may change buckets. Those of a user show among the user's API tokens. Setting `Cache-Control` or `Content-Disposition` at an upload, which the reference of Cloudflare's API does not document, and changing the content type of an object that is there. Compaction and snapshot expiration of Basin Catalog, deleting a catalog with its tables, and catalogs of buckets held to FedRAMP, which are in beta. The ciphers of a domain. The log of a Super Slurper migration, and migrating only listed keys. A SAS token for Azure with Sippy, which takes the account's key here. |
| Registrar | Renewing by hand, restoring and transferring domains, changing contacts, the transfer lock and what WHOIS shows, and registering premium domains or those whose registry asks for more about the registrant, such as .us, .uk and .ca. A domain is registered to the account's default contact, which is set there with the payment method. |
| Rules | Adding page rules and editing what they do, since newer rules replace them; those there can be turned on and off, moved and deleted. In a cache rule: Cache Reserve, extra ports, the read timeout, range requests, `Vary` and header values in the cache key, which show and stay as they are. Adding files to a snippet, and trying one out before saving it. Custom error assets, which a rule can name; the headers of a custom error, which stay as they are; and previews of Cloudflare's own error pages. |
| Security insights | Starting a scan and marking an insight as a false positive or an accepted risk. |
| Waiting rooms | The page visitors wait on, its language, the queueing method, further hosts and paths, events and rules, which stay as they are. How many wait right now. |
| Stream | Files over 200 MB, which go up in parts: upload them from an address or in the dashboard. Playing a video, whose page opens in the browser. Signing keys, watermarks, clips, more audio tracks, webhooks, simulcasting, links for others to upload with, and analytics. |
| Web Analytics | Changing how a site gets its snippet, turning a site off and leaving out visitors from the EU. |
| Workers | Editing the code of a Worker of several modules, which is read only here. Adding and editing bindings of the rarer types, such as rate limits, mTLS certificates and Secrets Store, which can be viewed and deleted. Splitting traffic between more than two versions. Counting and charting stored logs, saved queries, and looking at traces. Connecting a Worker to a repository, the build token, deploy hooks, and the build settings of a single preview. Requiring sign-in for all Workers at once, or on a single hostname of one, though the applications that do show here. Uploading a script to a dispatch namespace, and the settings of one there. |
| Websites | Changing the plan, which charges the account and is led to in the dashboard. Traffic from more than 30 days ago, and narrowing it to one country, path or host. Ordering an advanced certificate, which costs money and is led to in the dashboard, deleting one, and where the private key of your own certificate may be kept. An origin or client certificate from a signing request of your own, and client certificates of your own authority. Image transformations, and buying Automatic Platform Optimization for a website on the free plan. Network speed tests, what visitors measured beside a speed test, which Web Analytics has, the advice of Lighthouse, and deleting tests. What a health check saw over time. AI crawlers by host, country or type of content, which of them ignore `robots.txt`, and charging them for visits. |
| Tunnels | Origin settings other than TLS verification, the server name and the Host header. The form shows those a hostname has, and keeps them. Choosing which traffic devices send to Cloudflare, which private routes depend on. Following the logs of several connectors at once. |
| K2 | Writing and reading records, and creating and deleting subscriptions, which a stream takes at its own address. No link to the dashboard either: Cloudflare documents no page for K2 there. |
| Flagship | Conditions in groups, with "and" and "or" nested: they are shown and kept, and edited in the dashboard. A read-only session does not try flags. |
| Workers VPC | VPC networks, which are bound in Wrangler. A service's connections and errors, which the dashboard charts. Uploading certificates: those of the account are chosen from a list. |
| URL Scanner | Searching the public scans of others, scanning many addresses at once, from another country or with headers of your own, the HAR file, the page's HTML, cookies and console messages. Scans cannot be deleted. The list has the latest 100; the Free plan reaches back 50 scans and has no unlisted ones. |

**Open in dashboard**, in the menu of each service and of what it opens, leads to the same place there in your browser.

Models of Workers AI that only answer over a WebSocket, or whose input is their own, such as decision models, do not run in the playground. It sends no pictures to image generation or embedding models, and no tools to text models.

## Sizes

| What | At most |
| --- | --- |
| Object uploaded to R2 | 300 MB. Larger ones need R2's S3 API. A folder is uploaded without them, one request for each file, and Cloudflare takes 1,200 requests in five minutes. |
| Image uploaded to Images | 10 MB |
| Video uploaded to Stream | 200 MB. Cloudflare fetches up to 30 GB from an address. |
| Value in KV | 25 MiB |
| Value in Secrets Store | 64 KiB |
| SQL file imported into D1 | 5 GiB |
| Static asset of a Worker | 25 MiB for each file |
| CSV file for a list | 32 MiB |
