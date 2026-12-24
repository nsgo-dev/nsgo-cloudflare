# Design

A console for people who run things: dense enough to scan, quiet enough to find the one line that is wrong. The language is that of a developer platform's dashboard: ink on a near-white canvas, hairlines for structure, colour only for meaning.

The packages' views take every colour, radius and type size from the host app's NSGo theme, so they look like the app they stand in. The values here are Flaredeck's theme, in `apps/flaredeck/theme.go`.

## Colour

| Role | Light | Dark |
| --- | --- | --- |
| Canvas | `#ffffff` | `#0a0a0a` |
| Inset | `#fafafa` | `#111111` |
| Text | `#171717` | `#ededed` |
| Muted text | `#666666` | `#a1a1a1` |
| Faint text | `#737373` | `#8a8a8a` |
| Hairline | `#ebebeb` | `#242424` |
| Primary action | ink on canvas, reversed | canvas on ink, reversed |
| Link, focus, information | `#0761d1` | `#52a8ff` |
| Warning, and "proxied" | `#ab570a` | `#f5a623` |
| Danger, failure | `#c50000` | `#ff6166` |
| Success, healthy | `#1a7f45` | `#62c073` |

One filled button at most per page: the thing one came to make. Everything else is secondary, ghost or in the "more" menu. Red fills only the button that destroys.

## Type

The platform's own font, with its monospaced one for what is copied into other tools: IDs, addresses, record contents, SQL, logs. Titles 15/20 semibold, body 13/18, captions 12/16. Weight and colour make the hierarchy, not size.

## Space

A grid of 4. A page's edge is 12, the same as the header's; rows are at least 40 high on desktops and 44 under a finger; groups stand 20 apart. Radius 6 for controls, 12 for dialogs. A shadow only on what floats.

## Layout

- A sidebar of services beside the selected one; one column below 720 points.
- Lists are tables with a hairline under each row: the name first, in ink; the rest muted; state last, as a badge. Below 560 points a row stacks into two lines.
- A resource opens as a page of the same column, with a back button; editing is a dialog; a list never opens a second window.
- Charts have one colour for one series, no grid but the baseline's hairline, and their number in words above them.

## Words

Sentence case. A button says its verb, an empty list says what is missing, an error says what Cloudflare said. No sentence that explains what the layout already shows.
