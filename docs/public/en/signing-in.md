---
title: Signing in
description: Create an API token with the permissions you need, sign in, and know where the credentials are kept.
group: Flaredeck
order: 5
---

## Sign in with an API token

1. On the sign-in page, choose **Create a token**. Cloudflare's token form opens in your browser with the permissions filled in.
2. Take out what you do not use ([Permissions](#permissions)), and limit the token to the accounts and websites you want.
3. Create the token and copy it. Cloudflare shows it once.
4. Paste it under **API token** and choose **Connect**.

Flaredeck keeps the token only after Cloudflare accepted it and it reaches at least one account. A token for websites alone works too: the accounts come from the websites.

## Permissions

The form asks for these, and for `account_settings` (read) to list the accounts. A service whose permission is missing shows Cloudflare's refusal with the names of the permissions it uses and a button to edit the token. From then on it has a lock in the sidebar, until it loads. The others work.

To look without changing anything, choose **Create a read-only token**: its form asks for `read` in place of `edit` and leaves out purging the cache. Live logs need more: add **Workers Tail: Read** for those of Workers, and **Cloudflare Tunnel: Edit** for those of tunnels. To see Logpush jobs, set **Logs** to **Edit**, for the account and for the websites. To read the data of Durable Objects, set **Workers Scripts** to **Edit**.

The keys are the ones the link gives to [Cloudflare's token form](https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/). They ask for `edit` unless the table says otherwise.

| For | Keys |
| --- | --- |
| Home | `account_analytics` (read), `zone` (read), `analytics` (read), `argotunnel` (read), `page` (read) |
| Websites | `zone`, `zone_settings`, `cache` (purge), `ssl_and_certificates`, `analytics` (read), `billing` (read) |
| DNS | `dns` |
| Email | `email_routing_rule`, `email_routing_address`, `workers_scripts` (read) |
| Rules | `dynamic_redirect`, `zone_transform_rules`, `managed_headers`, `cache_settings`, `config_settings`, `origin`, `response_compression`, `page_rules` |
| Firewall | `zone_waf`, `firewall_services` |
| Web Analytics | `account_settings`, `account_analytics` (read), `zone` (read) |
| Workers | `workers_scripts`, `workers_routes`, `account_analytics` (read), `zone` (read) |
| Durable Objects, Workflows | `workers_scripts`, `account_analytics` (read) |
| Pages | `page` |
| Queues | `queues`, `account_analytics` (read) |
| R2 object storage | `workers_r2`, `account_analytics` (read), `account_api_tokens` (read), `zone` (read) |
| D1 databases | `d1`, `account_analytics` (read) |
| Workers KV | `workers_kv_storage`, `account_analytics` (read) |
| Hyperdrive | `query_cache` |
| Vectorize | `vectorize` |
| Analytics Engine | `account_analytics` (read) |
| Pipelines | `workers_r2` (read) |
| Workers AI | `ai` |
| AI Gateway | `aig` |
| Images | `images` |
| Stream | `stream` |
| Access | `access`, `access_acct`, `access_service_token`, `access_audit_log` (read), `teams` (read) |
| Gateway | `teams`, `account_analytics` (read) |
| Devices | `teams` |
| Tunnels | `argotunnel`, `dns`, `zone` (read) |
| Turnstile | `challenge_widgets`, `account_analytics` (read) |
| Account and profile | `account_settings` |
| Members | `account_settings`, `zone` (read) |
| API tokens | `account_api_tokens` (read), `zone` (read) |
| Audit log | `account_settings` (read) |
| Logpush | `account_logs`, `logs` |
| Notifications | `account_settings`, `zone` (read), `page` (read), `argotunnel` (read), `access_service_token` (read) |
| Billing | `billing` (read) |
| Lists, bulk redirects | Not filled in. Add **Account Filter Lists: Edit** and **Bulk URL Redirects: Edit** in the form. |

### Add what the form leaves out

Cloudflare documents no key for these permissions, so the form leaves them out. Add those you use:

| For | Permission |
| --- | --- |
| Stored logs of Workers | **Workers Observability: Read** |
| Load balancing of a website | **Load Balancers: Edit**, and **Load Balancing: Monitors and Pools: Edit** among the account's |
| Zaraz of a website | **Zaraz: Edit** |
| Destinations of the logs and traces of Workers | **Workers Observability: Edit** |
| Browser Run | **Browser Rendering: Edit**, which the dashboard may call **Browser Run: Edit** |
| Realtime | **Realtime: Edit** |
| URL Scanner | **URL Scanner: Edit** |
| Bot settings of Firewall | **Bot Management: Edit** |
| HTTP DDoS protection of Firewall | **HTTP DDoS Managed Ruleset: Edit** |
| Waiting rooms | **Waiting Rooms: Edit** |
| URL normalization of Rules | **Sanitize: Edit** |
| Custom errors and error pages of Rules | **Custom Error Rules: Edit**, **Custom Pages: Edit** |
| Snippets of Rules | **Snippets: Edit** |
| Tracing a request in Rules | **Allow Request Tracer: Read** of the account |
| Cloud Connector of Rules | **Cloud Connector: Edit** |
| Testing a policy of Access | **Access: Policy Test: Edit** |
| Basin Catalog of an R2 bucket | **Workers R2 Data Catalog: Edit** |
| Pipelines | **Workers Pipelines: Edit** |
| Certificates of Hyperdrive and Workers VPC | **Account: SSL and Certificates: Edit**, or **Read** to choose among those uploaded |
| Containers | **Containers: Edit** |
| K2 | **K2 Config: Edit** |
| Flagship | **Flagship: Edit**, and **Flagship: Evaluate** to try a flag |
| Logpush jobs with Zero Trust logs | **Zero Trust: PII: Read** |
| Workers VPC, and choosing its services in Hyperdrive | **Connectivity Directory: Admin** |

### See security insights

The filled-in form leaves them out. Add **Account Security Center Insights** to the form: **Read** shows them, and **Edit** also archives and restores them.

### See and register domains

The filled-in form does not ask for this. Add the account permission for Registrar: read shows the domains, and write also turns auto-renew on and off and registers domains, which charges the account.

The filled-in form does not ask for Email Sending, whose key Cloudflare does not document. For the **Sending** tab of a website's email, add **Email Sending: Edit** among the account's permissions.

The form does not ask for Secrets Store or AI Search. To use them, add **Account > Secrets Store: Edit**, or **Account > AI Search: Edit** and **Account > AI Search: Run**, there. Adding a provider key to an AI gateway puts it into the Secrets Store, so it needs that permission too.

The logs of AI gateways are in Workers Logs for accounts that made their first gateway on September 24, 2026 or later. To see them, add **Workers Observability: Read**, which the form does not ask for either.

### See and run Workers Builds

The filled-in form does not ask for this. Add **Account > Workers CI: Edit**, which Cloudflare's guides also call Workers Builds Configuration; **Read** shows builds and their logs without starting any. The token has to be a user's: Cloudflare refuses one that belongs to an account here.

### Manage API tokens

The filled-in form does not let Flaredeck change API tokens, nor R2's access keys, which are tokens too. Sign in with a token that may:

- For your own tokens, make it from Cloudflare's **Create additional tokens** template.
- For an account's tokens and R2's access keys, give it **Account API Tokens: Edit**. Cloudflare asks for a super administrator, or a member allowed to provision API tokens.

### Manage the account, members and your profile

The filled-in form asks for **Account Settings: Edit**. It covers the account's name, abuse contact and two-factor rule, inviting people, changing their roles and removing them, notifications, and the sites of Web Analytics. Set it to **Read** to keep Flaredeck from changing those. For members, the token's user must be a Super Administrator with a verified email address.

Your profile and the accounts you are in belong to your user, so they need a user token, not an account's, or the global API key. Give the token **User Details: Edit** for the profile, and **Memberships: Edit** to answer invitations and leave accounts.

### Set spend limits

The filled-in form asks for **Billing: Read**, which shows usage, its cost and the limits. To set and delete limits, change it to **Edit**.

## Sign in with the global API key

Choose **Global API key** and enter the account's email and the key. It can do whatever the user can, so prefer a token.

## Keep several sign-ins

**Settings > Add another sign-in** opens the sign-in page again and keeps the sign-in in use, such as for a second user or a token that reaches another account.

- **Settings** then lists the sign-ins by their accounts and the token's name, and choosing one switches to it. On a desktop, **File** does too.
- The sign-in page lists them under the form. The bin beside one removes it from Flaredeck, after asking.
- **Settings > Sign out** removes the one in use and leaves the others.
- Flaredeck opens with the one used last.
- Signing in with a token that is saved already, such as after rolling it, replaces the saved one.

## Lock Flaredeck

**Settings > Lock when away** asks for Face ID, Touch ID, a fingerprint, Windows Hello or the device's passcode before Flaredeck shows anything. It is off until you choose a time.

- Flaredeck locks at launch, and signs in only once you have unlocked it.
- It locks after 1, 5 or 15 minutes behind other apps or out of sight, and on a computer also after that long without a key or the pointer being used, or when the computer wakes from sleep.
- What you were doing is still there after unlocking.
- Changing the setting asks for the same.
- **Sign out** on the lock deletes all saved sign-ins from the keychain, for when you cannot unlock.

The setting shows only where the system can ask: not on Linux, and not on a device without a passcode. The lock covers the window. It does not encrypt anything, and the app switcher of a phone may still show what was in the window.

## Sign in from the environment

When there is no saved sign-in to open, Flaredeck signs in with the token in `CLOUDFLARE_API_TOKEN`, and does not store it:

```sh
CLOUDFLARE_API_TOKEN=your-token go tool nsgo dev
```

## Where the credentials are

- They are kept in the system's keychain: Keychain on macOS and iOS, Credential Manager on Windows, the Secret Service (GNOME Keyring, KWallet) on Linux, the Android Keystore.
- The list of sign-ins, with the names of accounts and tokens and no credentials, is in Flaredeck's own settings.
- A proxy's user name and password are kept in the keychain too.
- The [widget](flaredeck.md#the-widget) gets numbers and names from Flaredeck, and no credentials.
- Flaredeck sends the credentials to `api.cloudflare.com` alone.
- Without a keychain, as on a Linux desktop that runs none, Flaredeck says so, and you stay signed in until you quit.
- **Settings > Sign out** deletes those in use from the keychain. The token itself stays valid until you delete it at Cloudflare.

## See what you are signed in with

The info button beside the account's name, over the sidebar, shows the account's ID, with a button to copy it, and the credential in use: a user's token, an account's token or the global API key, whether a token is active, and when it expires. A token's name shows when the token has **API Tokens: Read**, or **Account API Tokens: Read** for an account's, and its user's email when it has **User Details: Read**.

## When it does not work

| Message | What to do |
| --- | --- |
| Cloudflare does not accept these credentials. | Copy the whole token again, and check that it has not expired or been deleted. |
| These credentials reach no account. | Give the token access to an account or a website. |
| The keychain did not save the credentials… | Unlock or set up the system's keychain, then sign in again. |
