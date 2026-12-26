package main

import (
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
)

// notices are the system's notifications of what ended while the user was elsewhere, off until the user turns them on.
type notices struct {
	on preference[bool]
	// refused is whether the system lets the app show none, as far as it was asked.
	refused *core.Signal[bool]
	// waiting is the notification that was pressed while the app was locked.
	waiting string
}

func newNotices(app *core.Scope) notices {
	return notices{on: newPreference[bool](app, "notify"), refused: core.NewSignal(app, false)}
}

// turn has the user asked for the permission the first time, and stays off without it.
func (s *state) turnNotices(on bool) {
	if !on {
		s.notices.on.Set(false)
		return
	}
	s.app.RequestNotificationPermission(func(p core.NotificationPermission) {
		s.notices.refused.Set(p != core.NotificationsGranted)
		s.notices.on.Set(p == core.NotificationsGranted)
	})
}

// checkNotices finds out whether the user took the permission back since, in the system's settings.
func (s *state) checkNotices() {
	if s.notices.on.GetUntracked() {
		s.app.NotificationPermission(func(p core.NotificationPermission) { s.notices.refused.Set(p != core.NotificationsGranted) })
	}
}

func (s *state) noticesSetting(cx *core.Scope) ui.SettingsItem {
	text := locales.NotifyWhen(cx)
	if s.notices.refused.Get() {
		text = locales.NotifyRefused(cx)
	}
	return ui.SettingsItem{ID: "notify", Title: locales.Notifications(cx), Description: text, Control: ui.Switch{Label: locales.Notifications(cx), Checked: s.notices.on.Get, OnChange: s.turnNotices, TestID: "notify"}}
}

// ended shows a notification of e unless the user looks at the window, whose content is in cx.
func (w *window) ended(cx *core.Scope, e console.Ended) {
	if !w.notices.on.GetUntracked() || core.Untracked(cx, func() core.Lifecycle { return cx.Env().Lifecycle() }) == core.LifecycleActive {
		return
	}
	id := strings.Join([]string{strconv.Itoa(w.number), e.Service, e.Account, e.ID}, "/")
	// Without the permission the system shows nothing, which is what the user chose there.
	_ = w.app.ShowNotification(core.Notification{ID: id, Title: e.Title, Body: e.Detail}, nil)
}

// pressed goes to the place of the notification called id: in the window it is of, or in the first when that one is gone or the notification is from an earlier launch. Behind the lock it waits for the user to open that.
func (s *state) pressed(id string) {
	if len(s.windows) == 0 {
		// The tray has kept the app without one, which the lock needs as much as the place does.
		s.openFirst(func(*window) { s.pressed(id) })
		return
	}
	if s.notices.waiting = ""; s.lock.locked.GetUntracked() {
		s.notices.waiting = id
		return
	}
	parts := strings.SplitN(id, "/", 4)
	if len(parts) < 4 {
		return
	}
	w := s.windows[0]
	for _, o := range s.windows {
		if strconv.Itoa(o.number) == parts[0] {
			w = o
		}
	}
	w.self.Focus()
	w.goTo(parts[1], parts[2])
}

// goTo shows service of account, unless the window holds what that would lose and the user keeps it. A dialog over the page is what the user is at, and stays.
func (w *window) goTo(service, account string) {
	if core.Untracked(w.app, w.commands.Covered) {
		return
	}
	if now := w.account.GetUntracked(); now == "" || now == account {
		if shown := core.Untracked(w.app, w.commands.Switcher); shown != nil {
			shown.Pick(service)
			return
		}
	}
	if !w.holding() {
		w.app.Batch(func() {
			w.account.Set(account)
			w.place.Set(console.Place{Service: service})
		})
	}
}
