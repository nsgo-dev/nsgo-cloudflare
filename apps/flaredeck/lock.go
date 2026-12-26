package main

import (
	"context"
	"errors"
	"os"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// lock covers the app until the user has shown the system who they are.
type lock struct {
	// after is how many minutes away it waits, 0 when the app does not lock.
	after preference[int]
	// offered reports whether the system can ask for a face, a fingerprint or a passcode.
	offered *core.Signal[bool]
	locked  *core.Signal[bool]
	// asking is while the system asks, asked once it did by itself, and refusal why it did not open.
	asking  *core.Signal[bool]
	asked   bool
	refusal *core.Signal[string]
	// confirm asks over the lock, where the window's own may wait under it.
	confirm *kit.Confirm
	// begun says that the app has opened the last sign-in, which it does not before the first unlocking.
	begun bool
}

// lockMinutes are the choices of lock.after.
var lockMinutes = []int{1, 5, 15}

func newLock(app *core.Scope) lock {
	return lock{after: newPreference[int](app, "lock"), offered: core.NewSignal(app, false), locked: core.NewSignal(app, false), asking: core.NewSignal(app, false), refusal: core.NewSignal(app, ""), confirm: kit.NewConfirm(app)}
}

func (l *lock) close() {
	l.asked = false
	l.refusal.Set("")
	l.locked.Set(true)
}

// watch locks once the user has been away for as long as they chose: the app behind others or out of sight, no key or pointer used, or the computer asleep, however long that was.
func (s *state) watch() {
	app, l := s.app, &s.lock
	var left time.Time
	wakes := core.Untracked(app, app.Env().SystemWakes)
	app.Effect(func() {
		woken, active := app.Env().SystemWakes() != wakes, app.Env().Lifecycle() == core.LifecycleActive
		wakes = app.Env().SystemWakes()
		after := time.Duration(l.after.Get()) * time.Minute
		if after <= 0 || l.locked.Get() {
			left = time.Time{}
			return
		}
		// A phone stops the app's clock while it sleeps, but not the time of day.
		now := app.Now().Round(0)
		if woken || !left.IsZero() && now.Sub(left) >= after {
			l.close()
			return
		}
		if active {
			left = time.Time{}
			if desktop.CanReadIdleTime(app) {
				app.Cleanup(desktop.WatchIdle(app, after, func(idle bool) {
					if idle {
						l.close()
					}
				}))
			}
			return
		}
		if left.IsZero() {
			left = now
		}
		app.AfterFunc(after-now.Sub(left), l.close)
	})
}

// begin opens the last sign-in, once.
func (s *state) begin() {
	if s.lock.begun {
		return
	}
	s.lock.begun = true
	s.readProxy(func() { s.restore(os.Getenv(tokenVariable)) })
}

// authenticate has the system ask who the user is, for reason. It asks once at a time.
func (s *state) authenticate(reason string, then func(core.BiometricResult)) {
	l := &s.lock
	if l.asking.GetUntracked() {
		return
	}
	l.asking.Set(true)
	s.app.AuthenticateUser(reason, core.UserAuthOptions{AllowDeviceCredential: true}, func(r core.BiometricResult) {
		l.asking.Set(false)
		then(r)
	})
}

func (s *state) unlock() {
	s.lock.refusal.Set("")
	s.authenticate(locales.Unlock(s.app), func(r core.BiometricResult) {
		switch r {
		case core.BiometricSuccess:
			s.lock.locked.Set(false)
			s.begin()
		case core.BiometricCancelled:
		case core.BiometricUnavailable:
			s.lock.refusal.Set(locales.CannotUnlock(s.app))
		default:
			s.lock.refusal.Set(locales.NotUnlocked(s.app))
		}
	})
}

// lockAfter changes the setting for who can open the lock, so that it neither shuts its owner out nor goes away for somebody at their desk. Where the system can ask nobody any more, it can only be turned off.
func (s *state) lockAfter(minutes int) {
	if minutes == s.lock.after.GetUntracked() {
		return
	}
	s.authenticate(locales.ChangeLock(s.app), func(r core.BiometricResult) {
		if r == core.BiometricSuccess || r == core.BiometricUnavailable && minutes == 0 {
			s.lock.after.Set(minutes)
		}
	})
}

// abandon is the way out for who cannot open the lock: it forgets every sign-in, since the page after it would open the others, and the lock with them. It stays shut while the keychain does not let them go.
func (s *state) abandon() {
	keys := []string{}
	for _, l := range s.logins.GetUntracked().All {
		if !l.passing {
			keys = append(keys, l.Key)
		}
	}
	if len(keys) == 0 {
		keys = append(keys, secretAccount)
	}
	var gone []string
	s.inTurn(func() error {
		for _, key := range keys {
			if err := s.secrets.Delete(key); err != nil && !errors.Is(err, core.ErrSecretsUnavailable) {
				return err
			}
			gone = append(gone, key)
		}
		return nil
	}, func(err error) {
		s.change(func(l *logins) {
			l.All = slices.DeleteFunc(l.All, func(l login) bool { return slices.Contains(gone, l.Key) || err == nil && l.passing })
		})
		for _, key := range gone {
			delete(s.opened, key)
		}
		if err != nil {
			s.lock.refusal.Set(locales.StillKept(s.app, session.Message(err)))
			return
		}
		clear(s.opened)
		s.account.Set("")
		s.lock.begun = true
		s.show(nil, false)
		s.readProxy(func() { s.loading.Set(false) })
		s.lock.after.Set(0)
		s.lock.locked.Set(false)
	})
}

// lockScreen covers the window, dialogs and all, and has the system ask as soon as the user is there.
func (s *state) lockScreen(cx *core.Scope) core.Node {
	l := &s.lock
	kit.Covers(cx, l.locked.Get)
	cx.Effect(func() {
		if l.locked.Get() && cx.Env().Lifecycle() == core.LifecycleActive && !l.asked {
			l.asked = true
			cx.Untrack(s.unlock)
		}
	})
	return base.Dialog{Open: l.locked.Get, NoCloseOnEscape: true, NoCloseOnBackdropPress: true, Animation: core.ModalNone, LabelFunc: func() string { return locales.Locked(cx) }, TestID: "lock",
		LayerStyle: core.Style{JustifyContent: core.JustifyStart, AlignItems: core.AlignStretch},
		PopupStyle: ui.FillRest.Merge(core.Style{Background: core.ColorBackground, Color: core.ColorText, PaddingEnv: core.EnvAll(core.EnvSafeArea)}),
		Children: []core.Node{core.Func(func(dialog *core.Scope) core.Node {
			return kit.Root(dialog, func(*core.Scope) core.Node {
				return core.VStack(ui.FillRest.Merge(core.Style{AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 16, Padding: core.All(24)}),
					l.confirm,
					core.Icon{SVGFunc: lucide.Lock, Style: core.Style{Width: core.Pt(28), Height: core.Pt(28), Color: core.ColorTextMuted}},
					core.Text{Content: locales.Locked(cx), Role: core.RoleHeader, Style: ui.TypeTitle.Merge(core.Style{TextAlign: core.TextAlignCenter})},
					core.Show{When: func() bool { return l.refusal.Get() != "" }, Then: func(*core.Scope) core.Node {
						return core.Text{ContentFunc: l.refusal.Get, Role: core.RoleAlert, Style: ui.TypeBody.Merge(core.Style{Color: core.ColorDanger, TextAlign: core.TextAlignCenter, MaxWidth: core.Pt(360)}), TestID: "lock-refusal"}
					}},
					core.VStack(core.Style{Gap: 8, Width: core.Pct(100), MaxWidth: core.Pt(240)},
						ui.Button{Text: locales.Unlock(cx), Busy: l.asking.Get, OnPress: s.unlock, Style: core.Style{Width: core.Pct(100)}, TestID: "unlock"},
						ui.Button{Text: locales.SignOut(cx), Variant: ui.ButtonGhost, Style: core.Style{Width: core.Pct(100)}, TestID: "lock-sign-out", OnPress: func() {
							l.confirm.Ask(locales.AbandonTitle(cx), locales.AbandonText(cx), locales.SignOut(cx), func(context.Context) error { return nil }, s.abandon)
						}}))
			})
		})}}
}
