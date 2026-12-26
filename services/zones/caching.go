package zones

import (
	"cmp"
	"context"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/zones/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// Caching is a zone's page for dropping cached files and for how they are kept. It fills what holds it.
type Caching struct {
	Session *session.Session
	ZoneID  string
	// ZoneName makes the examples of what to purge the zone's own.
	ZoneName string
	// AccountID is for the way to Cloudflare's dashboard, which asks for the account without it.
	AccountID string
	// Back, when set, puts a back button before the title.
	Back func()
}

// Render implements core.Node.
func (v Caching) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

const day = 24 * time.Hour

// browserTTLs are the times the page offers beside the origin's own.
var browserTTLs = []time.Duration{30 * time.Minute, time.Hour, 2 * time.Hour, 4 * time.Hour, 8 * time.Hour, 16 * time.Hour, day, 2 * day, 4 * day, 8 * day, 16 * day, 30 * day, 365 * day}

func (v Caching) build(cx *core.Scope) core.Node {
	client := NewClient(v.Session)
	s := newSettings(cx, client, v.ZoneID, CacheLevel, BrowserCacheTTL, AlwaysOnline, TieredCache, SmartTieredCache)
	confirm := kit.NewConfirm(cx)
	custom := core.NewSignal(cx, false)
	page := s.page(cx, locales.Caching(cx), "caching", kit.DashCaching.In(v.AccountID, v.ZoneName), v.Back, nil, func(cx *core.Scope) []core.Node {
		ttls := []ui.Option[string]{{Value: "0", Label: locales.OriginHeaders(cx)}}
		for _, d := range browserTTLs {
			ttls = append(ttls, ui.Option[string]{Value: strconv.Itoa(int(d.Seconds())), Label: kit.Length(cx, d)})
		}
		return []core.Node{
			ui.FormSection{Title: locales.PurgeCache(cx), Children: []core.Node{
				purgeRow(cx, client, v.ZoneID, confirm, locales.EverythingCached(cx), locales.Purge(cx)),
				ui.FormRow{Title: locales.PurgeSome(cx), Control: ui.Button{Text: locales.Choose(cx), Label: locales.PurgeSome(cx), Variant: ui.ButtonSecondary, OnPress: func() { custom.Set(true) }, TestID: "purge-custom"}},
			}},
			ui.FormSection{Title: locales.CacheRules(cx), Children: []core.Node{
				s.choice(locales.CacheLevel(cx), CacheLevel, []ui.Option[string]{
					{Value: "aggressive", Label: locales.LevelStandard(cx)}, {Value: "simplified", Label: locales.LevelIgnore(cx)}, {Value: "basic", Label: locales.LevelNone(cx)}}),
				s.choice(locales.BrowserTtl(cx), BrowserCacheTTL, ttls),
				s.toggle(locales.AlwaysOnline(cx), AlwaysOnline),
			}},
			ui.FormSection{Title: locales.TieredCache(cx), Children: []core.Node{
				s.toggle(locales.TieredCacheOn(cx), TieredCache),
				// A topology means nothing without tiers.
				core.Show{When: func() bool { return s.value(TieredCache) == On }, Then: func(cx *core.Scope) core.Node {
					return s.toggle(locales.SmartTiers(cx), SmartTieredCache)
				}},
			}},
		}
	})
	return core.Group{page, v.purgeForm(cx, client, custom), confirm}
}

// purgeRow drops the whole cache, once the user agrees.
func purgeRow(cx *core.Scope, client *Client, zoneID string, confirm *kit.Confirm, title, action string) core.Node {
	return ui.FormRow{Title: title, Control: ui.Button{Text: action, Label: locales.PurgeEverything(cx), Variant: ui.ButtonSecondary, TestID: "purge-everything", OnPress: func() {
		confirm.Ask(locales.PurgeTitle(cx), locales.PurgeText(cx), locales.PurgeEverything(cx),
			func(ctx context.Context) error { return client.PurgeEverything(ctx, zoneID) },
			func() { kit.Notify(cx, locales.Purged(cx)) })
	}}}
}

// What the purge dialog's lines name.
const (
	byURL    = "url"
	byPrefix = "prefix"
	byHost   = "host"
	byTag    = "tag"
)

func (v Caching) purgeForm(cx *core.Scope, client *Client, open *core.Signal[bool]) core.Node {
	kind, text := core.NewSignal(cx, byURL), core.NewSignal(cx, "")
	cx.Effect(func() {
		if open.Get() {
			text.Set("")
		}
	})
	site := cmp.Or(v.ZoneName, "example.com")
	label := func() string {
		switch kind.Get() {
		case byPrefix:
			return locales.PrefixLines(cx)
		case byHost:
			return locales.HostLines(cx)
		case byTag:
			return locales.TagLines(cx)
		}
		return locales.UrlLines(cx)
	}
	example := func() string {
		switch kind.Get() {
		case byPrefix:
			return site + "/blog"
		case byHost:
			return "www." + site
		case byTag:
			return "product-42"
		}
		return "https://" + site + "/app.css"
	}
	return kit.Form{Open: open, Title: locales.PurgeCache(cx), Action: locales.Purge(cx), TestID: "purge-form",
		Valid: func() bool { _, ok := purgeOf(kind.Get(), text.Get()); return ok },
		Submit: func() func(ctx context.Context) error {
			p, _ := purgeOf(kind.GetUntracked(), text.GetUntracked())
			return func(ctx context.Context) error { return client.Purge(ctx, v.ZoneID, p) }
		},
		Done: func() { kit.Notify(cx, locales.Purged(cx)) },
		Fields: []core.Node{
			ui.Tabs[string]{Equal: true, Value: kind.Get, OnChange: kind.Set, Label: locales.PurgeBy(cx), TestID: "purge-kind", Options: []ui.Option[string]{
				{Value: byURL, Label: "URL", TestID: "purge-url"}, {Value: byPrefix, Label: locales.Prefix(cx), TestID: "purge-prefix"},
				{Value: byHost, Label: locales.Host(cx), TestID: "purge-host"}, {Value: byTag, Label: locales.Tag(cx), TestID: "purge-tag"}}},
			core.VStack(core.Style{Gap: 6},
				core.Text{ContentFunc: label, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
				ui.Input{Value: text.Get, OnChange: text.Set, LabelFunc: label, PlaceholderFunc: example, Multiline: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone,
					Style: core.Style{Height: core.Pt(132), FontFamily: ui.Mono, FontSize: 12}, TestID: "purge-lines"}),
		}}
}

// purgeOf reads one thing a line; ok is false while there is none, or one that is no URL.
func purgeOf(kind, text string) (p Purge, ok bool) {
	var lines []string
	for line := range strings.Lines(text) {
		if line = strings.TrimSpace(line); line == "" {
			continue
		}
		switch kind {
		case byURL:
			if u, err := url.Parse(line); err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "" {
				return Purge{}, false
			}
		case byPrefix, byHost:
			// Cloudflare refuses a scheme here, which an address copied from a browser has.
			if _, rest, found := strings.Cut(line, "://"); found {
				line = rest
			}
			// What is cached goes by the host visitors asked for, without its port, and a purge that matches nothing says so nowhere.
			host, path, more := strings.Cut(line, "/")
			if line = input.Host(host); kind == byPrefix && more {
				line += "/" + path
			}
			if line == "" {
				return Purge{}, false
			}
		}
		lines = append(lines, line)
	}
	switch kind {
	case byPrefix:
		p.Prefixes = lines
	case byHost:
		p.Hosts = lines
	case byTag:
		p.Tags = lines
	default:
		p.URLs = lines
	}
	return p, len(lines) > 0
}
