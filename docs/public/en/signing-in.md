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

The form asks for these. Services whose permission is missing show Cloudflare's refusal, and the others work. To look without changing anything, set **Edit** to **Read**.

The keys are the ones the link gives to [Cloudflare's token form](https://developers.cloudflare.com/fundamentals/api/how-to/account-owned-token-template/). They ask for `edit` unless the table says otherwise.

| For | Keys |
| --- | --- |
| Accounts, members, audit log, Web Analytics | `account_settings` (read) |
| Websites | `zone`, `zone_settings`, `cache` (purge), `ssl_and_certificates` (read), `analytics` (read) |
| DNS | `dns` |
| Email Routing | `email_routing_rule`, `email_routing_address` |
| Rules | `dynamic_redirect`, `zone_transform_rules`, `managed_headers`, `cache_settings`, `config_settings`, `origin`, `response_compression`, `page_rules` |
| Firewall | `zone_waf`, `firewall_services` |
| Workers, Durable Objects, Workflows | `workers_scripts`, `workers_routes` |
| Metrics of an account's services, Web Analytics | `account_analytics` (read) |
| Pages | `page` |
| Queues | `queues` |
| R2 | `workers_r2` |
| D1 | `d1` |
| KV | `workers_kv_storage` |
| Hyperdrive | `query_cache` |
| Vectorize | `vectorize` |
| Workers AI | `ai` |
| AI Gateway | `aig` |
| Access | `access`, `access_acct`, `access_service_token`, `access_audit_log` (read) |
| Gateway | `teams` |
| Devices | `teams` |
| Tunnels | `argotunnel` |
| Turnstile | `challenge_widgets` |
| Lists, bulk redirects | Not filled in. Add **Account Filter Lists: Edit** and **Bulk URL Redirects: Edit** in the form. |
| API tokens of the account, access keys of R2 | `account_api_tokens` (read) |

### Change Web Analytics sites

The filled-in form lets Flaredeck see the sites and their numbers. To add and delete sites and change their rules, set **Account Settings** to **Edit** in the form.

### See security insights

The filled-in form leaves them out. Add **Account Security Center Insights** to the form: **Read** shows them, and **Edit** also archives and restores them.

### See and register domains

The filled-in form does not ask for this. Add the account permission for Registrar: read shows the domains, and write also turns auto-renew on and off and registers domains, which charges the account.

The filled-in form does not ask for Email Sending, whose key Cloudflare does not document. For the **Sending** tab of a website's email, add **Email Sending: Edit** among the account's permissions.

The form does not ask for Secrets Store or AI Search. To use them, add **Account > Secrets Store: Edit**, or **Account > AI Search: Edit** and **Account > AI Search: Run**, there.

### Manage API tokens

The filled-in form does not let Flaredeck change API tokens, nor R2's access keys, which are tokens too. Sign in with a token that may:

- For your own tokens, make it from Cloudflare's **Create additional tokens** template.
- For an account's tokens and R2's access keys, give it **Account API Tokens: Edit**. Cloudflare asks for a super administrator, or a member allowed to provision API tokens.

### Manage the account, members and your profile

The filled-in form lets Flaredeck list members, not change them. To invite people, change their roles or remove them, give the token **Account Settings: Edit**. Its user must be a Super Administrator with a verified email address. The account's name, abuse contact and two-factor rule need the same permission.

Your profile and the accounts you are in belong to your user, so they need a user token, not an account's, or the global API key. Give the token **User Details: Edit** for the profile, and **Memberships: Edit** to answer invitations and leave accounts.

## Sign in with the global API key

Choose **Global API key** and enter the account's email and the key. It can do whatever the user can, so prefer a token.

## Keep several sign-ins

**Settings > Add another sign-in** opens the sign-in page again and keeps the sign-in in use, such as for a second user or a token that reaches another account.

- **Settings** then lists the sign-ins by their accounts and the token's name, and choosing one switches to it. On a desktop, **File** does too.
- The sign-in page lists them under the form. The bin beside one removes it from Flaredeck, after asking.
- **Settings > Sign out** removes the one in use and leaves the others.
- Flaredeck opens with the one used last.
- Signing in with a token that is saved already, such as after rolling it, replaces the saved one.

## Sign in from the environment

When there is no saved sign-in to open, Flaredeck signs in with the token in `CLOUDFLARE_API_TOKEN`, and does not store it:

```sh
CLOUDFLARE_API_TOKEN=your-token go tool nsgo dev
```

## Where the credentials are

- They are kept in the system's keychain: Keychain on macOS and iOS, Credential Manager on Windows, the Secret Service (GNOME Keyring, KWallet) on Linux, the Android Keystore.
- The list of sign-ins, with the names of accounts and tokens and no credentials, is in Flaredeck's own settings.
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
