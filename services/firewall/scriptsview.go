package firewall

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// scriptState is a badge of what stands out about s, and "" for a script like most.
func scriptState(cx *core.Scope, s Script) (string, ui.BadgeVariant) {
	switch {
	case s.Malicious():
		return locales.Malicious(cx), ui.BadgeDanger
	case s.Status == ScriptInfrequent:
		return locales.SeldomSeen(cx), ui.BadgeNeutral
	case s.Status == ScriptInactive:
		return locales.NotSeen(cx), ui.BadgeNeutral
	}
	return "", ui.BadgeNeutral
}

// scriptsScreen is the page of the scripts that visitors' browsers loaded, to read.
func (p *page) scriptsScreen(cx *core.Scope) base.NavPage {
	scripts := kit.NewResource(cx, p.Session, p.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Scripts, error) {
		return p.client.Scripts(ctx, p.ZoneID)
	})
	query, open, shown := core.NewSignal(cx, ""), core.NewSignal(cx, false), core.NewSignalFunc(cx, Script{}, nil)
	assets, settings := kit.DashWebAssets.In(p.AccountID, p.ZoneName), kit.DashSecurity.In(p.AccountID, p.ZoneName)
	list := kit.Async[Scripts]{Resource: scripts, IsEmpty: func(s Scripts) bool { return len(s.List) == 0 },
		Empty: core.Dynamic(func(cx *core.Scope) core.Node {
			if s, _ := scripts.Get(); !s.Watched {
				return kit.Blank{Icon: lucide.EyeOff, Title: locales.ScriptsOff(cx), TestID: "scripts-off", Action: kit.DashboardButton(cx, settings)}
			}
			return kit.Blank{Icon: lucide.FileCode, Title: locales.NoScripts(cx), TestID: "no-scripts"}
		}),
		Then: func(cx *core.Scope, get func() Scripts) core.Node {
			rows := func() []Script {
				q := query.Get()
				return slices.DeleteFunc(slices.Clone(get().List), func(s Script) bool {
					return !kit.Matches(q, append([]string{s.URL, s.Host}, s.Pages...)...)
				})
			}
			state := func(s Script) string { text, _ := scriptState(cx, s); return text }
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, query, locales.SearchScripts(cx))),
				core.Show{When: func() bool { return !get().Watched }, Then: func(cx *core.Scope) core.Node {
					return core.View{Style: core.Style{Padding: core.Symmetric(4, kit.Gutter)}, Children: []core.Node{core.Text{Content: locales.ScriptsOff(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "scripts-off"}}}
				}},
				kit.Table[Script]{TestID: "script", Label: locales.ClientScripts(cx), Rows: rows, Key: func(s Script) string { return s.ID }, Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoScriptMatch(cx), TestID: "no-match"},
					OnOpen: func(s Script) {
						shown.Set(s)
						open.Set(true)
					},
					Columns: []kit.Column[Script]{
						{Title: locales.ScriptUrl(cx), Flex: 3, Compare: kit.ByText(func(s Script) string { return s.URL }), Text: func(s Script) string { return s.URL }},
						{Title: locales.Host(cx), Flex: 1, Compare: kit.ByText(func(s Script) string { return s.Host }), Text: func(s Script) string { return s.Host }},
						{Title: locales.LastSeen(cx), Width: 120, Compare: kit.ByTime(func(s Script) time.Time { return s.Last }), Text: func(s Script) string { return kit.Ago(cx, s.Last) }},
						{Title: locales.Status(cx), Width: 120, Trailing: true, Text: state, Cell: func(cx *core.Scope, row func() Script) core.Node {
							return core.Show{When: func() bool { return state(row()) != "" }, Then: func(cx *core.Scope) core.Node {
								return ui.Badge{TextFunc: func() string { return state(row()) }, VariantFunc: func() ui.BadgeVariant { _, v := scriptState(cx, row()); return v }}
							}}
						}},
					}})
		}}
	info := core.Dynamic(func(cx *core.Scope) core.Node {
		s := shown.Get()
		return kit.Info{Open: open, Title: locales.Script(cx), TestID: "script-info", Children: []core.Node{kit.Field{Label: locales.ScriptUrl(cx), Control: code(s.URL, "script-url")}, p.scriptRows(cx, s)}}
	})
	return kit.Page{Title: locales.ClientScripts(cx), TestID: "client-scripts", Back: func() { p.nav.Pop(1) }, Body: core.VStack(ui.FillRest, list, info),
		Actions: []core.Node{kit.Refresh(cx, scripts.Loading, scripts.Refetch), kit.DashboardMenu(cx, assets)}}.Screen(cx)
}

// scriptRows are what is known of s besides its address.
func (p *page) scriptRows(cx *core.Scope, s Script) core.Node {
	var rows []core.Node
	row := func(title, value string) {
		if value != "" {
			rows = append(rows, ui.FormRow{Title: title, Value: func() string { return value }})
		}
	}
	score := func(title string, n int) {
		if n > 0 {
			row(title, strconv.Itoa(n))
		}
	}
	state, _ := scriptState(cx, s)
	row(locales.Status(cx), state)
	row(locales.ReportedAs(cx), strings.Join(s.Categories, ", "))
	score(locales.Integrity(cx), s.Integrity)
	score(locales.Malware(cx), s.Malware)
	score(locales.Magecart(cx), s.Magecart)
	score(locales.Cryptomining(cx), s.Cryptomining)
	row(locales.FirstSeen(cx), kit.Time(cx, s.First))
	row(locales.LastSeen(cx), kit.Time(cx, s.Last))
	if len(s.Pages) > 0 {
		rows = append(rows, ui.FormRow{Title: locales.SeenOn(cx), Detail: strings.Join(s.Pages, "\n"), TestID: "script-pages"})
	}
	return ui.FormSection{Children: rows}
}
