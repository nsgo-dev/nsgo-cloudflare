package main

import (
	"cmp"
	"runtime"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// issues is where a problem is reported.
const issues = "https://github.com/nsgo-dev/nsgo-cloudflare/issues"

// systems are the platforms by the names their makers give them.
var systems = map[core.OS]string{core.OSMacOS: "macOS", core.OSIOS: "iOS", core.OSAndroid: "Android", core.OSWindows: "Windows", core.OSLinux: "Linux"}

// about is what a report needs to know of the app and what it runs on, in English for who reads it, and nothing of whose it is.
func about(cx *core.Scope) string {
	env := cx.Env()
	system := cmp.Or(systems[env.OS()], string(env.OS()))
	if v := env.OSVersion(); v.Major > 0 {
		system += " " + v.String()
	}
	return "Flaredeck " + cmp.Or(core.App().Version, "(development)") + ", " + system + ", " + runtime.GOARCH
}

// helpMenu leads to the guides and to where problems are reported.
func (s *state) helpMenu() desktop.MenuItem {
	open := func(address string) func() { return func() { s.app.OpenURL(address, nil) } }
	return desktop.MenuItem{Role: desktop.MenuHelpMenu, Label: locales.Help(s.app), Items: []desktop.MenuItem{
		{Label: locales.Guides(s.app), OnSelect: open(locales.GuidesAddress(s.app))},
		{Label: locales.Report(s.app), OnSelect: open(issues)},
		{Separator: true},
		{Label: locales.CopyVersion(s.app), OnSelect: func() { s.app.SetClipboard(core.Untracked(s.app, func() string { return about(s.app) })) }},
	}}
}

// help is helpMenu for the settings, which phones have alone.
func (s *state) help(cx *core.Scope) ui.SettingsCategory {
	leads := func(id, title, to, address string) ui.SettingsItem {
		return ui.SettingsItem{ID: id, Title: title, Control: ui.Link{Text: to, Href: address, Label: title, TestID: id, Style: core.Style{Color: ui.ColorInfo, FontSize: 13}}}
	}
	return ui.SettingsCategory{ID: "help", Title: locales.Help(cx), Icon: lucide.CircleQuestionMark, Groups: []ui.SettingsGroup{{ID: "help", Items: []ui.SettingsItem{
		leads("guides", locales.Guides(cx), "nsgo.dev", locales.GuidesAddress(cx)),
		leads("report", locales.Report(cx), "github.com", issues),
		{ID: "version", Title: locales.Version(cx), Description: about(cx), Control: kit.CopyButton(cx, locales.Version(cx), func() string { return about(cx) })},
	}}, s.diagnostics(cx)}}
}
