package main

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// link is a place in an account, the one that shows when account is empty.
type link struct {
	account string
	place   console.Place
}

// linkScheme is that of the app's own links, which nsgo.yaml registers: flaredeck://ACCOUNT/SERVICE/ITEM/PAGE, of which only the service has to be there after the account.
const linkScheme = "flaredeck"

// linkTo is the app's link to a place.
func linkTo(account string, place console.Place) string {
	address := linkScheme + "://" + account
	for _, part := range []string{place.Service, place.Item, place.Page} {
		if part == "" {
			break
		}
		address += "/" + url.PathEscape(part)
	}
	return address
}

// parseLink reads one of the app's own links, or an address of Cloudflare's dashboard that the app has the page of. A link that would lead a request elsewhere is none: see tame.
func parseLink(address string) (link, bool) {
	address = strings.TrimSpace(address)
	if account, place, ok := console.ParseDashboardURL(address); ok {
		return link{account, place}, tame(place.Item)
	}
	u, err := url.Parse(address)
	if err != nil || u.Scheme != linkScheme {
		return link{}, false
	}
	parts := strings.Split(strings.Trim(u.EscapedPath(), "/"), "/")
	for i, part := range parts {
		if parts[i], err = url.PathUnescape(part); err != nil {
			return link{}, false
		}
	}
	if parts = append(parts, "", ""); len(parts) > 5 || parts[0] == "" {
		return link{}, false
	}
	return link{u.Host, console.Place{Service: parts[0], Item: parts[1], Page: parts[2]}}, tame(parts[1])
}

// tame reports whether item stays the one name it is in the path of a request, into which Cloudflare's SDK puts it as it is.
func tame(item string) bool {
	return !slices.ContainsFunc(strings.Split(item, "/"), func(s string) bool { return s == "." || s == ".." })
}

// openLinks shows the place of the last of links, once somebody is signed in and the app is not locked. Whoever wrote a link chose what is in it, so it does no more than that.
func (s *state) openLinks(links []string) {
	if len(links) == 0 {
		return
	}
	l, ok := parseLink(links[len(links)-1])
	if !ok || !slices.ContainsFunc(s.all, func(v console.Service) bool { return v.ID == l.place.Service }) {
		s.notice.Set(locales.LinkUnknown(s.app))
		return
	}
	s.link.Set(&l)
}

// followLinks has the window in front go where the last link leads.
func (s *state) followLinks() {
	s.app.OnOpenLinks(s.openLinks)
	followed := 0
	s.app.Effect(func() {
		l, ses := s.link.Get(), s.session.Get()
		if l == nil || ses == nil || s.lock.locked.Get() || len(s.windows) == 0 {
			return
		}
		s.link.Set(nil)
		followed++
		this := followed
		w := s.windows[0]
		if m := desktop.MainWindow(s.app); m != nil {
			w = s.windows[max(slices.IndexFunc(s.windows, func(o *window) bool { return o.self == m }), 0)]
		}
		if w.self != nil {
			w.self.Focus()
		}
		if l.account == "" || l.account == w.account.GetUntracked() {
			w.lead(*l)
			return
		}
		// The console shows its first account for one that it does not know.
		var ctx context.Context
		s.app.Run(func() { ctx = s.app.Context() })
		go func() {
			accounts, err := ses.Accounts(ctx)
			s.app.Post(func() {
				switch {
				case s.session.GetUntracked() != ses || ctx.Err() != nil || followed != this:
				case err != nil:
					s.notice.Set(session.Message(err))
				case !slices.ContainsFunc(accounts, func(a session.Account) bool { return a.ID == l.account }):
					s.notice.Set(locales.LinkElsewhere(s.app))
				default:
					w.lead(*l)
				}
			})
		}()
	})
}

// lead shows the place of l in the window, once the user agrees to lose what is not saved.
func (w *window) lead(l link) {
	if l.account == "" {
		l.account = w.account.GetUntracked()
	}
	open := func() {
		// A phone's console that is not there yet starts with the page, and one that is goes to it.
		w.opening = w.commands.Switcher() == nil
		w.app.Batch(func() {
			w.settingsOpen.Set(false)
			w.account.Set(l.account)
			w.place.Set(l.place)
		})
		// Where the page showed already, a phone may have the sidebar over it.
		if c := core.Untracked(w.app, w.commands.Switcher); c != nil {
			c.Pick(l.place.Service)
		}
	}
	here := l == link{w.account.GetUntracked(), w.place.GetUntracked()} && !w.settingsOpen.GetUntracked()
	if here || !w.holding() {
		open()
		return
	}
	w.asker().Ask(locales.LeaveTitle(w.app), locales.LeaveText(w.app), locales.Leave(w.app), func(context.Context) error { return nil }, open)
}

// copyLink copies the link to the page that shows, and pasteLink opens the one that was copied.
func (w *window) copyLink() {
	if c := core.Untracked(w.app, w.commands.Switcher); c != nil {
		w.app.SetClipboard(core.Untracked(w.app, c.Link))
	}
}

func (w *window) pasteLink() {
	w.app.ReadClipboard(func(text string) { w.openLinks([]string{text}) })
}
