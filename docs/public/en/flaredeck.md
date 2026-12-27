---
title: Build and run
description: Build Flaredeck from source for desktops and phones, and look around with sample data.
group: Flaredeck
order: 4
---

You need [Go](https://go.dev/dl/) 1.27.5 or later. NSGo's tool comes with the repository.

```sh
git clone https://github.com/nsgo-dev/nsgo-cloudflare
cd nsgo-cloudflare/apps/flaredeck
go tool nsgo dev
```

`dev` builds Flaredeck for this computer and opens it. macOS and iOS need Xcode, and Linux needs GTK 4 and a few more libraries: see [NSGo's requirements](https://nsgo.dev/docs/getting-started/#requirements).

## Look around without an account

Choose **Look around with sample data** on the sign-in page. It opens a made-up account that lives in memory: every service has data, changes stick until you leave, and nothing reaches Cloudflare. **Settings > Leave the demo** goes back.

## Build packages

From `apps/flaredeck`:

```sh
go tool nsgo build                      # every target of nsgo.yaml
go tool nsgo build -target macos_arm64  # one of them
```

The packages go to `dist/releases`. macOS and iOS packages need a Mac with Xcode, so on another computer name the target you want.

| System | Targets |
| --- | --- |
| macOS | `macos_arm64`, `macos_x64` |
| Windows | `windows_x64`, `windows_arm64` |
| Linux | `linux_x64`, `linux_arm64` |
| Phones and tablets | `ios`, `android` |

- The repository names no signing files, so give yours before you hand a package out: see [Signing](https://nsgo.dev/docs/building/signing/).
- The Android app does not run yet ([Limits](limits.md#android)).

## Keyboard shortcuts

They are in the menus too, and work on a tablet or phone with a keyboard.

| For | macOS, iPadOS | Others |
| --- | --- | --- |
| Go to a service, a website or an item | ⌘K | Ctrl+K |
| Refresh the page | ⌘R | Ctrl+R |
| Go to the page's filter | ⌘F | Ctrl+F |
| Add something, such as a DNS record or a Worker | ⌘N | Ctrl+N |
| Open another window | | Ctrl+Shift+N |
| Go back a page | ⌘[ | Alt+← |
| Show one of the first nine services | ⌘1–⌘9 | Ctrl+1–Ctrl+9 |
| Open the settings | ⌘, | Ctrl+, |

The menu greys out what the page in front does not have. **Go** lists all services.

## Find anything

The magnifier beside the account, or ⌘K, opens **Go to**. It finds services, websites and their pages, Workers, Pages projects, R2 buckets, D1 databases, KV namespaces, queues and tunnels by name or ID. It asks for those lists once for each account, when you first open it. Items of the other services are there once you have opened the service.

Paste an address of Cloudflare's dashboard to open the same page in Flaredeck.

## Pinned and recent

**Pin** in a page's menu keeps a Worker, a bucket, a website's page or any other item at the top of the sidebar, and **Unpin** takes it out. Under them are the last three items you opened. **Go to** has the pinned ones and the last eight before you type.

Each sign-in and account has its own. Flaredeck stores their names and IDs on your device, and deletes them when you sign out. An item that was deleted at Cloudflare goes from there once you open it.

## Links

**Copy link** in a page's menu copies a `flaredeck://` link to that service or item, for a note or a runbook. Opening one shows the page, and changes nothing. Flaredeck switches to the link's account when your sign-in reaches it, waits until you are signed in and past the lock, and asks first when something is not saved.

On a desktop, **Go > Open copied link** also takes an address of Cloudflare's dashboard, such as `https://dash.cloudflare.com/<account>/example.com/dns/records`, and shows the same page in Flaredeck. An address of `dash.cloudflare.com` that you click still opens in the browser.

The next launch opens where you left, at the item too.

On a touch screen, pull a page down to refresh it. When you come back to Flaredeck after three minutes or more, the page in front is read again by itself, and stays where you left it. It waits while a dialog is open, rows are selected or something is not saved.

A list or an item you have opened before shows at once while it is read again, unless you changed something in between. When Cloudflare cannot be reached, it stays, with a line that says how old it is. This is kept in memory until you sign out, and holds no secret values.

Click a column's title to sort a list by it, and again for the other way round. On a phone, **Sort** over the list does the same. The menu of the websites, DNS records, Workers, R2 buckets, members, API tokens and security events has **Export as CSV**, which saves the rows that match the filter, also those not loaded yet. Of a single second with more than 100 security events, Cloudflare gives only the newest 100, and the page then says so. Keys and tokens are never in the file, nor is the query of an event's address. On phones and tablets, a link also has a button that shares it with another app.

## Notifications

**Settings > General > Notifications** tells you what ended while you are in another app: a deployment, a build, the encoding of a video or the scan of a web address whose page you left open, a file upload, an import or an export, a crawl of a site, and a tunnel in sight that went down. It is off until you turn it on, and the system then asks for your permission. A press on a notification opens the service it is about, unless a dialog is open in the window. Flaredeck has to be running: nothing is sent by a server. While you are away, the tunnels and the crawls you left open are asked for once a minute. A phone suspends apps in the background, so what ends then shows when you come back.

## When something goes wrong

**Settings > Help > Diagnostic log** keeps a line for each request to Cloudflare from then on: when, its method, its path with a placeholder for every ID and name, the status, how long it took and Cloudflare's error code. It has no address, query, header, content or credential, stays in memory, and is gone when you turn it off or quit. **Save** writes it to a file you choose.

After a crash, Flaredeck offers to save the report of it, which the settings keep until you do. Look through it before you pass it on: the message of an error may have a name in it. Nothing is ever sent by itself.

## More than one window

On Windows and Linux, **File > New window** opens another window with the same sign-in, at the page of the one it comes from. On a Mac, Flaredeck has one window. From there each goes its own way, so that two accounts or two services stand side by side. Closing one asks first when it has something that is not saved. Signing out and switching to another sign-in apply to all of them.

## In the menu bar and the Dock

**Settings > Show in the menu bar**, or **Show in the system tray** on Windows and Linux, adds an icon that is off until you turn it on. Its first line says how the account in use is, as the home page counts it: how many tunnels lost connections, how many websites are not active, and how many projects' latest deployment failed. While one of them is not zero, the icon has an exclamation mark. Like the home page, it leaves out a service that is not in the sidebar. Flaredeck asks for the three lists once for all its windows and no more often than every five minutes, only while the icon is on and you are signed in and past the lock.

The menu has what you pinned, **Purge cache** for a pinned website, which asks first, and **Quit Flaredeck**. While Flaredeck is locked or signed out, it says so and names nothing of the account.

With the icon on, Flaredeck keeps running when you close its last window, and opens one again from the icon, the Dock or the Start menu. A Linux desktop without a place for such icons, such as GNOME without an extension, shows none, and Flaredeck then quits with its last window as before.

The menu of Flaredeck's own icon in the Dock or the taskbar has what you pinned too, and **New window** on Windows and Linux. Windows keeps that menu while Flaredeck does not run, so there the pins are left out while **Lock when away** is on, and of a sign-in that is not saved.

## On a phone's home screen

Hold Flaredeck's icon for **Go to** and the first three things you pinned. Whoever holds the phone can see them, so they are there only while you are signed in with a saved sign-in and **Lock when away** is off.

## The widget

On Android and macOS, the widget **Last 24 hours** shows how many requests the websites and Workers of the account in use got, how many failed, which tunnels lost connections, and how old those numbers are. They are counted as on the home page, of the services in the sidebar and the first 50 websites. Flaredeck asks for them while it is in front, at most every 15 minutes and when you switch the account, so open it for new ones. With **Lock when away** on, the widget has the numbers without the names of the account and the tunnels. It is empty while you are signed out, and with a sign-in that is not saved.

On a Mac the widget needs a signed package. `go tool nsgo build -target macos_arm64 -sign -` signs one without a certificate, for the Mac that builds it.

A widget on an iPhone or iPad reads what the app tells it from an App Group, and a build without a provisioning profile cannot have one, so Flaredeck has none there.

## Share files to R2

On Android, Flaredeck is among the apps that a photo or a file can be shared to. It asks for the bucket and the folder, and for the account when the sign-in reaches several, then opens that folder and uploads as if you had chosen the files there: it asks before it replaces an object, and each file can have up to 300 MB. While Flaredeck is locked or signed out, the files wait until you are in.

An iPhone or iPad does not offer it. Its share sheet opens an extension, which hands files to the app through an App Group, and a build without a provisioning profile cannot have one.

## Settings

**Settings** is under the sidebar and on the sign-in page, and on macOS in the Flaredeck menu.

- **Appearance**: **System**, **Light** or **Dark**. On a desktop, **View > Appearance** switches it too.
- **Language**: the system's, English or Simplified Chinese.
- **Open with**: the service that Flaredeck starts with, or the one you left. On a phone, it starts with the list of services unless you choose one here.
- **Lock when away**: Flaredeck asks for [who you are](signing-in.md#lock-flaredeck) at launch and after that long away.
- **Show in the menu bar** or **Show in the system tray**: [an icon](#in-the-menu-bar-and-the-dock) with the account's state and what you pinned.
- **Open at login**: Flaredeck opens as you log in to the computer, without a window while that icon is on. On macOS this needs a build in an app bundle, as `go tool nsgo build` makes it. The setting shows what the system says, so it follows a change in the system's own settings.
- **Sign-ins**: switch to another one, add one, or [sign out](signing-in.md#keep-several-sign-ins).
- **Sidebar**: which services it shows, and in which order. The shortcuts ⌘1–⌘9 and the **Go** menu follow it.
- **Network**: a [proxy](#use-a-proxy).
- **Help**: these guides, where to report a problem, and the version and system to paste into the report. On a desktop, the **Help** menu has them too.

### Use a proxy

**Settings > Network > Proxy** is there before you sign in too.

- **Environment variables**, the default, takes the proxy that `HTTPS_PROXY` and `NO_PROXY` name. An app opened from the Dock or the Start menu usually has neither.
- **Address** takes the one you enter, starting with `http://`, `https://` or `socks5://`, and a user name and a password where it needs them. **Check and save** asks Cloudflare for its public IP ranges through it, without your credentials, and keeps the address when that works. The user name and the password go to the system's keychain.
- **None** goes straight to Cloudflare, whatever the environment says.

Flaredeck does not read the proxy of the system's network settings.

## When Cloudflare has a problem

While Cloudflare is working on an incident, a line at the top of the window names it and leads to [its status page](https://www.cloudflarestatus.com). Closing the line hides it until there is another one. Flaredeck asks the status page every five minutes while it is in front, without your credentials.

Next: [sign in](signing-in.md) to your own account.
