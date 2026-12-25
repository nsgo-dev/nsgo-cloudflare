---
title: Introduction
description: Cloudflare's services as native views and Go clients for NSGo apps, and Flaredeck, the Cloudflare app made of them.
group: Overview
order: 1
---

NSGo Cloudflare is two things in one repository:

- **Flaredeck**, a Cloudflare client for macOS, Windows, Linux, iOS and Android, in English and Simplified Chinese.
- **The Go packages it is made of.** Each Cloudflare service is a package with a `Client`, which works without a UI, and a `View`, which an [NSGo](https://nsgo.dev/docs/) app shows as a page.

Nothing is released yet: there are no installers and no tagged version. You build the app from source, and Go takes the packages from the latest commit.

## Where to start

To manage your account:

1. [Build and run Flaredeck](flaredeck.md), and look around with sample data.
2. [Sign in](signing-in.md) with a token that has the permissions you need.

To write a program:

1. Find the package you need among the [services](services.md).
2. [Embed views](embedding.md) in your own app: one service, or the whole console.
3. Or [use the clients](clients.md) in a program without a UI.
4. [Test](testing.md) either against a Cloudflare account in memory.

[Limits](limits.md) lists what neither the app nor the packages do.

## Not made by Cloudflare

This project is not made or endorsed by Cloudflare. Cloudflare's names and marks are its own. The code is under the [Apache License 2.0](../../../LICENSE).
