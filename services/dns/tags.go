package dns

import (
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/input"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/dns/locales"
)

// maxTags is how many tags Cloudflare keeps for a record.
const maxTags = 20

// cleanTags makes tags of what was typed, each once.
func cleanTags(tags, before []string) []string {
	var list []string
	for _, t := range tags {
		if !slices.Contains(before, t) {
			// An input method writes a full-width colon.
			name, value, valued := strings.Cut(strings.Replace(strings.TrimSpace(t), "：", ":", 1), ":")
			if t = strings.TrimSpace(input.Narrow(name)); valued {
				t += ":" + strings.TrimSpace(value)
			}
		}
		if t != "" && !slices.Contains(list, t) {
			list = append(list, t)
		}
	}
	return list
}

// badTag reports whether Cloudflare would refuse t.
func badTag(t string) bool {
	name, value, _ := strings.Cut(t, ":")
	return name == "" || len(name) > 32 || utf8.RuneCountInString(value) > 100 || strings.ContainsFunc(name, func(c rune) bool {
		return c != '-' && c != '_' && (c < '0' || c > '9') && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z')
	})
}

// tagField is the tags of r in its dialog, unless its zone's plan has none.
func (p *page) tagField(cx *core.Scope, r Record) core.Node {
	if p.Free && len(r.Tags) == 0 {
		return nil
	}
	return kit.Field{Label: locales.Tags(cx), Rule: locales.TagRule(cx), Invalid: func() bool {
		list := p.tags.Entered()
		return len(list) > maxTags || slices.ContainsFunc(list, badTag)
	}, Control: p.tags.Input(ui.TagInput{Placeholder: locales.TagHint(cx), Label: locales.Tags(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "record-tags", RemoveLabel: func(t string) string { return locales.RemoveTag(cx, t) }})}
}

// canFlatten reports whether what the dialog holds is a record that Cloudflare flattens by choice: it always does so for a proxied one and for one at the zone's top.
func (p *page) canFlatten(r Record) bool {
	return p.typ.Get() == "CNAME" && !p.proxied.Get() && (!p.Free || r.Flatten) && !strings.EqualFold(p.full(p.name.Get()), input.ASCII(p.ZoneName))
}
