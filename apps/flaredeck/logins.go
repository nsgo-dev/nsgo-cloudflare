package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// secretAccount names the credentials of the first sign-in in the keychain, and is the start of the others' names. An app from before it kept several has its only one there, and no list.
const secretAccount = "credentials"

// environment is the key of the sign-in from tokenVariable, which the keychain does not have.
const environment = "environment"

// login is a saved sign-in: what tells it from the others. The credentials themselves are in the keychain alone.
type login struct {
	// Key names the credentials in the keychain.
	Key string `json:"key"`
	// Name is the accounts they reach, and Detail the token's name or the user's address, each empty while Cloudflare has not told.
	Name   string `json:"name,omitempty"`
	Detail string `json:"detail,omitempty"`
	// ID is the token's, or the user's address for a global key: signing in with the same one again, such as after rolling it, replaces the login.
	ID string `json:"id,omitempty"`
	// passing says that it lasts until the app quits, since the keychain does not have the credentials.
	passing bool
}

// logins are the saved sign-ins. Last is the key of the one last used, which the next launch opens, empty after signing out.
type logins struct {
	All  []login `json:"all"`
	Last string  `json:"last,omitempty"`
}

func (l logins) index(key string) int {
	return slices.IndexFunc(l.All, func(l login) bool { return l.Key == key })
}

// change edits the logins, and stores those that the keychain has.
func (s *state) change(edit func(*logins)) {
	l := s.logins.GetUntracked()
	l.All = slices.Clone(l.All)
	edit(&l)
	s.logins.Set(l)
	l.All = slices.DeleteFunc(slices.Clone(l.All), func(l login) bool { return l.passing })
	if l.Last != "" && l.index(l.Last) < 0 {
		// The next launch cannot open this one, and goes back to the one before it.
		l.Last = s.loginsStored.GetUntracked().Last
	}
	if l.index(l.Last) < 0 {
		l.Last = ""
	}
	_ = s.loginsStored.Set(l)
}

// using is the key of the login the window shows, empty at the sign-in page and in the demo.
func (s *state) using() string {
	if s.session.Get() == nil || s.demo.Get() {
		return ""
	}
	return s.logins.Get().Last
}

// switchable reports whether there is a login other than the one in use.
func (s *state) switchable() bool {
	using := s.using()
	return slices.ContainsFunc(s.logins.Get().All, func(l login) bool { return l.Key != using })
}

// inTurn runs work, which uses the keychain, on a goroutine, since it may wait for the user, after the work asked for before: what the user did last is what the keychain holds. then gets its error on the engine's goroutine.
func (s *state) inTurn(work func() error, then func(error)) {
	before, done := s.turn, make(chan struct{})
	s.turn = done
	go func() {
		defer close(done)
		if before != nil {
			<-before
		}
		err := work()
		s.app.Post(func() { then(err) })
	}()
}

// read gives then the credentials that the keychain has under key, which are not valid when it has none.
func (s *state) read(key string, then func(session.Credentials, error)) {
	var c session.Credentials
	s.inTurn(func() error {
		text, ok, err := s.secrets.Get(key)
		if err == nil && ok {
			// What does not decode is no credentials.
			_ = json.Unmarshal([]byte(text), &c)
		}
		return err
	}, func(err error) { then(c, err) })
}

// restore opens the login last used, or the token of the environment.
func (s *state) restore(environmentToken string) {
	l := s.logins.GetUntracked()
	key := l.Last
	if len(l.All) == 0 {
		key = secretAccount
	}
	fromEnvironment := func() bool {
		c := session.Credentials{Token: environmentToken}
		if c.Valid() {
			s.enter(environment, session.New(c, s.config), true)
		}
		return c.Valid()
	}
	if key == "" {
		fromEnvironment()
		s.loading.Set(false)
		return
	}
	s.read(key, func(c session.Credentials, err error) {
		defer s.loading.Set(false)
		if c.Valid() {
			s.enter(key, session.New(c, s.config), false)
			return
		}
		locked := err != nil && !errors.Is(err, core.ErrSecretsUnavailable)
		switch {
		case err == nil:
			s.change(func(l *logins) { l.remove(key) })
		case locked && len(l.All) == 0:
			// In the list it can be tried again, and a new sign-in does not take its place in the keychain.
			s.change(func(l *logins) { l.All, l.Last = append(l.All, login{Key: key}), key })
		}
		if !fromEnvironment() && locked {
			s.notice.Set(locales.NotRead(s.app, session.Message(err)))
		}
	})
}

func (l *logins) remove(key string) {
	l.All = slices.DeleteFunc(l.All, func(l login) bool { return l.Key == key })
	if l.Last == key {
		l.Last = ""
	}
}

// show puts ses in the window, nil for the sign-in page. A login still being read does not replace it any more.
func (s *state) show(ses *session.Session, demo bool) {
	s.asked++
	s.notice.Set("")
	if s.demo.GetUntracked() && !demo {
		s.account.Set("")
	}
	s.demo.Set(demo)
	s.session.Set(ses)
}

// enter shows ses as the login key, which joins the saved ones when it is new.
func (s *state) enter(key string, ses *session.Session, passing bool) {
	s.opened[key] = ses
	s.change(func(l *logins) {
		if l.index(key) < 0 {
			l.All = append(l.All, login{Key: key, passing: passing})
		}
		l.Last = key
	})
	s.show(ses, false)
	s.learn(key, ses)
}

// signedIn shows the console as ses and keeps c for the next launch, beside the logins there are.
func (s *state) signedIn(ses *session.Session, c session.Credentials) {
	key := secretAccount
	if s.logins.GetUntracked().index(key) >= 0 {
		key += "-" + rand.Text()
	}
	s.enter(key, ses, false)
	s.inTurn(func() error {
		data, err := json.Marshal(c)
		if err != nil {
			return err
		}
		return s.secrets.Set(key, string(data))
	}, func(err error) {
		if err == nil {
			return
		}
		s.change(func(l *logins) {
			if i := l.index(key); i >= 0 {
				l.All[i].passing = true
			}
		})
		if s.session.GetUntracked() == ses {
			s.notice.Set(locales.KeptOnlyNow(s.app, session.Message(err)))
		}
	})
}

// use switches to the login key, once the user agrees to lose what is not saved.
func (s *state) use(key string) {
	if core.Untracked(s.app, s.using) == key {
		return
	}
	if ses := s.opened[key]; ses != nil {
		s.ask(locales.Leave(s.app), func() { s.enter(key, ses, false) })
		return
	}
	s.asked++
	asked := s.asked
	s.read(key, func(c session.Credentials, err error) {
		switch {
		case s.asked != asked:
		case err != nil:
			s.notice.Set(locales.NotRead(s.app, session.Message(err)))
		case !c.Valid():
			s.change(func(l *logins) { l.remove(key) })
			s.notice.Set(locales.Gone(s.app))
		default:
			s.ask(locales.Leave(s.app), func() { s.enter(key, session.New(c, s.config), false) })
		}
	})
}

// another shows the sign-in page, and keeps the login in use among the saved ones.
func (s *state) another() {
	s.ask(locales.Leave(s.app), func() { s.show(nil, false) })
}

func (s *state) signOut() {
	demo, key := s.demo.GetUntracked(), core.Untracked(s.app, s.using)
	s.account.Set("")
	s.show(nil, false)
	if !demo {
		s.forget(key)
	}
}

// forget takes the login key off the list and its credentials out of the keychain. It comes back when the keychain does not let them go, for the user to try again.
func (s *state) forget(key string) {
	l := s.logins.GetUntracked()
	i := l.index(key)
	if i < 0 {
		return
	}
	gone := l.All[i]
	delete(s.opened, key)
	s.change(func(l *logins) { l.remove(key) })
	if gone.passing {
		return
	}
	s.inTurn(func() error { return s.secrets.Delete(key) }, func(err error) {
		// A system without a keychain kept nothing, and a new login may have taken the name since.
		if err == nil || errors.Is(err, core.ErrSecretsUnavailable) || s.logins.GetUntracked().index(key) >= 0 {
			return
		}
		s.change(func(l *logins) { l.All = append(l.All, gone) })
		s.notice.Set(locales.StillKept(s.app, session.Message(err)))
	})
}

// learn asks Cloudflare what the login key is, for its name. What Cloudflare does not tell stays as it was.
func (s *state) learn(key string, ses *session.Session) {
	var ctx context.Context
	s.app.Run(func() { ctx = s.app.Context() })
	go func() {
		accounts, err := ses.Accounts(ctx)
		if err != nil || len(accounts) == 0 {
			return
		}
		var names []string
		for _, a := range accounts[:min(len(accounts), 3)] {
			names = append(names, a.Name)
		}
		name := strings.Join(names, ", ")
		if len(accounts) > 3 {
			name += "…"
		}
		who, err := ses.Credential(ctx, accounts[0].ID)
		s.app.Post(func() {
			// The user may have signed out, or in with other credentials, meanwhile.
			if s.opened[key] != ses {
				return
			}
			s.change(func(l *logins) {
				i := l.index(key)
				l.All[i].Name = name
				if err != nil {
					return
				}
				l.All[i].ID, l.All[i].Detail = who.ID, who.Name
				if who.GlobalKey {
					l.All[i].ID = who.Email
				}
				if who.Name == "" {
					l.All[i].Detail = who.Email
				}
			})
			// Whether the keychain has the login is known once it has done what it was asked before.
			s.inTurn(func() error { return nil }, func(error) { s.replace(key) })
		})
	}()
}

// replace forgets the other logins with the token of the login key, unless that one lasts only until the app quits. Another may be in use by now, perhaps the very same one: it goes the next time.
func (s *state) replace(key string) {
	all := s.logins.GetUntracked().All
	i := slices.IndexFunc(all, func(l login) bool { return l.Key == key })
	if i < 0 || all[i].ID == "" || all[i].passing || core.Untracked(s.app, s.using) != key {
		return
	}
	for _, o := range all {
		if o.Key != key && o.ID == all[i].ID {
			s.forget(o.Key)
		}
	}
}

// called is what the login key is called, with a number when an earlier one has the same name.
func (s *state) called(cx *core.Scope, key string) (name, detail string) {
	l := s.logins.Get()
	i := l.index(key)
	if i < 0 {
		return "", ""
	}
	name, detail = l.All[i].Name, l.All[i].Detail
	n := 1
	for _, o := range l.All[:i] {
		if o.Name == name && o.Detail == detail {
			n++
		}
	}
	if name == "" {
		name = locales.SavedSignIn(cx)
	}
	if n > 1 {
		name += " (" + strconv.Itoa(n) + ")"
	}
	return name, detail
}

// label is called in one line.
func (s *state) label(cx *core.Scope, key string) string {
	name, detail := s.called(cx, key)
	if detail == "" {
		return name
	}
	return name + " · " + detail
}

func keyOf(l login) string { return l.Key }

// loginItems are the menu items that switch between the logins, while there is one to switch to.
func (s *state) loginItems(cx *core.Scope) core.Node {
	return core.Show{When: s.switchable, Then: func(cx *core.Scope) core.Node {
		return core.Group{
			core.Each(func() []login { return s.logins.Get().All }, keyOf, func(cx *core.Scope, l func() login, _ func() int) core.Node {
				key := core.Untracked(cx, l).Key
				return ui.MenuItem{TextFunc: func() string { return s.label(cx, key) }, Checked: func() bool { return s.using() == key }, OnSelect: func() { s.use(key) }, TestID: "use-" + key}
			}),
			ui.MenuSeparator{},
		}
	}}
}

// savedLogins lists the logins under the sign-in form.
func (s *state) savedLogins(cx *core.Scope) core.Node {
	return core.Show{When: func() bool { return len(s.logins.Get().All) > 0 }, Then: func(cx *core.Scope) core.Node {
		return core.VStack(core.Style{Gap: 6}, core.Text{Content: locales.SavedSignIns(cx), Role: core.RoleHeader, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, FontWeight: ui.Medium})},
			core.VStack(core.Style{Gap: 2, BorderWidth: 1, BorderColor: ui.ColorLine, CornerRadius: ui.RadiusControl, Padding: core.All(4)},
				core.Each(func() []login { return s.logins.Get().All }, keyOf, func(cx *core.Scope, l func() login, _ func() int) core.Node {
					key := core.Untracked(cx, l).Key
					return core.HStack(core.Style{Gap: 4, AlignItems: core.AlignCenter},
						ui.ListRow{TitleFunc: func() string { name, _ := s.called(cx, key); return name }, SubtitleFunc: func() string { _, detail := s.called(cx, key); return detail }, LabelFunc: func() string { return s.label(cx, key) },
							OnPress: func() { s.use(key) }, Style: core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1), MinWidth: core.Pt(0)}, TestID: "use-" + key},
						ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.Remove(cx) + " " + s.label(cx, key) }, OnPress: func() { s.remove(key) }, TestID: "remove-" + key})
				})),
		)
	}}
}

// remove forgets the login key once the user agrees.
func (s *state) remove(key string) {
	name := core.Untracked(s.app, func() string { return s.label(s.app, key) })
	s.confirm.Ask(locales.RemoveTitle(s.app), name+"\n"+locales.RemoveText(s.app), locales.Remove(s.app), func(context.Context) error { return nil }, func() { s.forget(key) })
}
