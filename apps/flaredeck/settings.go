package main

import (
	"slices"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
)

// preference is a choice of the user's that the next launch finds again.
type preference[T any] struct {
	*core.Signal[T]
	stored *core.Persisted[T]
}

// newPreference returns the choice kept under key, whose zero value is what the app does by itself.
func newPreference[T any](app *core.Scope, key string) preference[T] {
	var none T
	stored := core.NewPersisted(app, key, none, core.PersistOptions{})
	return preference[T]{Signal: core.NewSignalFunc(app, stored.GetUntracked(), nil), stored: stored}
}

// Set makes the choice. Losing it to a full disk costs the user a click at the next launch, so a failed save stays quiet.
func (p preference[T]) Set(v T) {
	p.Signal.Set(v)
	_ = p.stored.Set(v)
}

// languages are those of the app's words, each called as its speakers do.
var languages = []ui.Option[string]{{Value: "en", Label: "English"}, {Value: "zh-Hans", Label: "简体中文"}}

const settingsShortcut = "mod+,"

func (w *window) openSettings() { w.settingsOpen.Set(true) }

// settingsButton opens the settings from under the sidebar, which is the way to them on phones and on Linux desktops without a menu bar.
func (w *window) settingsButton(cx *core.Scope) core.Node {
	return ui.Button{Icon: lucide.Settings, LabelFunc: func() string { return locales.Settings(cx) }, Variant: ui.ButtonGhost, OnPress: w.openSettings, TestID: "settings"}
}

// settings are over what the window shows, and a page of their own where that is narrow.
func (w *window) settings(cx *core.Scope) core.Node {
	kit.Covers(cx, w.settingsOpen.Get)
	cx.Effect(func() {
		if w.settingsOpen.Get() {
			cx.DeviceCredentialAvailable(w.lock.offered.Set)
			w.checkNotices()
			w.atLogin.read(w.app)
			if !core.Untracked(cx, w.proxy.task.Busy) {
				w.proxy.way.Set(w.proxy.stored.GetUntracked().Way)
			}
		}
	})
	compact := core.NewMemo(cx, func() bool { return cx.Env().Window().Width < ui.CompactWidth })
	label := func() string { return locales.Settings(cx) }
	change := func(open bool, _ base.Reason) { w.settingsOpen.Set(open) }
	closing := func() { w.settingsOpen.Set(false) }
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if compact.Get() {
			return base.Dialog{Open: w.settingsOpen.Get, OnOpenChange: change, LabelFunc: label, TestID: "settings-page",
				LayerStyle: core.Style{JustifyContent: core.JustifyStart, AlignItems: core.AlignStretch},
				PopupStyle: ui.FillRest.Merge(core.Style{Background: core.ColorBackground, Color: core.ColorText, PaddingEnv: core.EnvEdges{Top: core.EnvSafeArea, Bottom: core.EnvSafeArea}}),
				Children: []core.Node{core.Func(func(cx *core.Scope) core.Node {
					return kit.Root(cx, func(cx *core.Scope) core.Node {
						return core.VStack(ui.FillRest, ui.NavHeader{Title: locales.Settings(cx), OnBack: closing, BackLabel: locales.Back(cx)},
							w.settingsPages(cx, ui.Settings{HideHeading: true, Narrow: func() bool { return true }}))
					})
				})}}
		}
		return ui.SettingsDialog{Open: w.settingsOpen.Get, OnOpenChange: change, Label: core.Untracked(cx, label), TestID: "settings-dialog", Content: func(narrow func() bool) core.Node {
			return core.Func(func(cx *core.Scope) core.Node {
				return kit.Root(cx, func(cx *core.Scope) core.Node {
					return w.settingsPages(cx, ui.Settings{Title: locales.Settings(cx), Narrow: narrow, OnClose: closing, CloseLabel: locales.Close(cx)})
				})
			})
		}}
	})
}

// settingsPages has view show the settings.
func (w *window) settingsPages(cx *core.Scope, view ui.Settings) core.Node {
	view.HideSearch, view.Category, view.TestID = true, w.category, "settings-pages"
	signedIn := core.NewMemo(cx, func() bool { return w.session.Get() != nil })
	lockable := core.NewMemo(cx, func() bool { return w.lock.offered.Get() || w.lock.after.Get() > 0 })
	return core.Dynamic(func(cx *core.Scope) core.Node {
		view.Categories = []ui.SettingsCategory{w.general(cx, view.Narrow, signedIn.Get(), lockable.Get()),
			{ID: "sidebar", Title: locales.Sidebar(cx), Icon: lucide.PanelLeft, Groups: []ui.SettingsGroup{{ID: "services", Items: []ui.SettingsItem{{ID: "services", Content: inCard(view.Narrow, w.sidebarSettings)}}}}},
			{ID: "network", Title: locales.Network(cx), Icon: lucide.Network, Groups: []ui.SettingsGroup{{ID: "proxy", Items: []ui.SettingsItem{{ID: "proxy", Content: inCard(view.Narrow, w.network)}}}}}, w.help(cx)}
		return view
	})
}

// inCard is content with the inset it needs, as narrow settings have their groups on cards.
func inCard(narrow func() bool, content func(cx *core.Scope, inset core.Edges) core.Node) core.Node {
	return core.Func(func(cx *core.Scope) core.Node {
		if narrow() {
			return content(cx, core.Symmetric(8, 12))
		}
		return content(cx, core.Edges{})
	})
}

func (w *window) general(cx *core.Scope, narrow func() bool, signedIn, lockable bool) ui.SettingsCategory {
	choice := func(id, title string, value func() string, set func(string), options func() []ui.Option[string]) ui.SettingsItem {
		return ui.SettingsItem{ID: id, Title: title, Control: ui.Select[string]{Label: title, Value: value, OnChange: set, OptionsFunc: options, TestID: id, Style: core.Style{Width: core.Pt(168)}}}
	}
	groups := []ui.SettingsGroup{{ID: "app", Items: []ui.SettingsItem{
		choice("appearance", locales.Appearance(cx), w.appearance.Get, w.appearance.Set, func() []ui.Option[string] {
			var options []ui.Option[string]
			for _, a := range w.appearanceChoices(cx) {
				options = append(options, ui.Option[string]{Value: a.value, Label: a.label})
			}
			return options
		}),
		choice("language", locales.Language(cx), w.language.Get, w.speak, func() []ui.Option[string] {
			return slices.Concat([]ui.Option[string]{{Label: locales.System(cx)}}, languages)
		}),
		choice("start", locales.OpenWith(cx), w.start.Get, w.start.Set, func() []ui.Option[string] {
			options := []ui.Option[string]{{Label: locales.LastUsed(cx)}}
			for _, v := range w.services() {
				if w.has(v.ID) {
					options = append(options, ui.Option[string]{Value: v.ID, Label: v.Title(cx)})
				}
			}
			return options
		}),
	}}}
	if lockable {
		groups[0].Items = append(groups[0].Items, ui.SettingsItem{ID: "lock", Title: locales.Lock(cx), Description: locales.LockAtLaunch(cx), Control: ui.Select[int]{Label: locales.Lock(cx), Value: w.lock.after.Get, OnChange: w.lockAfter, TestID: "lock-after", Style: core.Style{Width: core.Pt(168)}, OptionsFunc: func() []ui.Option[int] {
			options := []ui.Option[int]{{Label: locales.Off(cx)}}
			for _, m := range lockMinutes {
				options = append(options, ui.Option[int]{Value: m, Label: locales.AfterMinutes(cx, m)})
			}
			return options
		}}})
	}
	groups[0].Items = append(groups[0].Items, w.noticesSetting(cx))
	if desktop.IsAvailable(cx) {
		title, text, atLogin := locales.TraySystem(cx), locales.TrayStays(cx), locales.AtLoginQuiet(cx)
		if cx.Env().OS() == core.OSMacOS {
			title, atLogin = locales.TrayMenuBar(cx), locales.AtLoginMenuBar(cx)
		} else if w.tray.missing.Get() {
			text, atLogin = locales.TrayMissing(cx), ""
		}
		if w.atLogin.refused.Get() {
			atLogin = locales.AtLoginRefused(cx)
		}
		groups[0].Items = append(groups[0].Items, ui.SettingsItem{ID: "tray", Title: title, Description: text, Control: ui.Switch{Checked: w.tray.on.Get, OnChange: w.tray.on.Set, Label: title, TestID: "tray"}},
			ui.SettingsItem{ID: "at-login", Title: locales.AtLogin(cx), Description: atLogin, Control: ui.Switch{Checked: w.atLogin.on.Get, OnChange: func(on bool) { w.atLogin.choose(w.app, on) }, Label: locales.AtLogin(cx), TestID: "at-login"}})
	}
	if signedIn {
		groups = append(groups, ui.SettingsGroup{ID: "sign-ins", Title: locales.SignIns(cx), Items: []ui.SettingsItem{{ID: "sign-ins", Content: inCard(narrow, w.signIns)}}})
	}
	return ui.SettingsCategory{ID: "general", Title: locales.General(cx), Icon: lucide.Settings, Groups: groups}
}

// speak has the app use language, or the system's for "". The window's console is built anew for it, so the user is asked when it holds something. A change of the system's language waits for that instead, and so do the other windows.
func (w *window) speak(language string) {
	if language == w.language.GetUntracked() {
		return
	}
	w.ask(locales.Leave(w.app), func() {
		w.language.Set(language)
		w.app.SetLocale(language)
		w.spoken.Set(w.spoken.GetUntracked() + 1)
	})
}

// signIns are the saved logins with the one in use, and the ways to another and out.
func (w *window) signIns(cx *core.Scope, inset core.Edges) core.Node {
	then := func(work func()) func() {
		return func() {
			w.settingsOpen.Set(false)
			work()
		}
	}
	return core.VStack(core.Style{Gap: 12, Padding: inset},
		core.Show{When: func() bool { return !w.demo.Get() && len(w.logins.Get().All) > 0 }, Then: func(cx *core.Scope) core.Node {
			return core.VStack(core.Style{Gap: 2}, core.Each(func() []login { return w.logins.Get().All }, keyOf, func(cx *core.Scope, l func() login, _ func() int) core.Node {
				key := core.Untracked(cx, l).Key
				using := func() bool { return w.using() == key }
				return ui.ListRow{TitleFunc: func() string { name, _ := w.called(cx, key); return name }, SubtitleFunc: func() string { _, detail := w.called(cx, key); return detail }, LabelFunc: func() string { return w.label(cx, key) },
					Selected: using, OnPress: then(func() { w.use(key) }), TestID: "use-" + key,
					Trailing: core.Show{When: using, Then: func(cx *core.Scope) core.Node {
						return core.Icon{SVGFunc: lucide.Check, Style: core.Style{Width: core.Pt(14), Height: core.Pt(14), Color: core.ColorText}}
					}}}
			}))
		}},
		core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap},
			core.Show{When: func() bool { return !w.demo.Get() }, Then: func(cx *core.Scope) core.Node {
				return ui.Button{Text: locales.AddSignIn(cx), Icon: lucide.Plus, Variant: ui.ButtonSecondary, OnPress: then(w.another), TestID: "add-sign-in"}
			}},
			ui.Button{TextFunc: func() string { return w.leaveLabel(cx) }, Icon: lucide.LogOut, Variant: ui.ButtonSecondary, OnPress: then(w.leave), TestID: "sign-out"}))
}
