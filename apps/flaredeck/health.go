package main

import (
	"context"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/desktop"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/services/home"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// healthEvery is how long an answer about an account stands.
const healthEvery = 5 * time.Minute

// health is how much of an account needs a look, counted as the home page does: tunnels without all their connections, websites that are not active and projects whose latest deployment failed. A list that could not be read has unread, and one whose service is not in the sidebar leftOut.
type health struct{ down, inactive, failed int }

const unread, leftOut = -1, -2

// unasked is the health of an account that Cloudflare says nothing of.
var unasked = health{unread, unread, unread}

func (h health) troubled() bool { return h.down > 0 || h.inactive > 0 || h.failed > 0 }

func (h health) text(cx *core.Scope) string {
	var parts []string
	shown, missing := 0, 0
	for _, one := range []struct {
		n     int
		words func(*core.Scope, int) string
	}{{h.down, locales.TunnelsDown}, {h.inactive, locales.WebsitesInactive}, {h.failed, locales.DeploymentsFailed}} {
		switch {
		case one.n == leftOut:
			continue
		case one.n == unread:
			missing++
		case one.n > 0:
			parts = append(parts, one.words(cx, one.n))
		}
		shown++
	}
	switch {
	case shown == 0:
		return locales.NothingToCheck(cx)
	case missing == shown:
		return locales.NotAsked(cx)
	case missing > 0:
		parts = append(parts, locales.NotAll(cx))
	case len(parts) == 0:
		return locales.AllWell(cx)
	}
	return strings.Join(parts, " · ")
}

// askHealth asks for the lists of the services that has reports.
func askHealth(ctx context.Context, ses *session.Session, account string, has func(service string) bool) health {
	c, h := home.NewClient(ses), unasked
	var w sync.WaitGroup
	if has("tunnels") {
		w.Go(func() { h.down = troubled(ctx, account, c.Tunnels, home.Tunnel.Troubled) })
	}
	if has("zones") {
		w.Go(func() {
			h.inactive = troubled(ctx, account, c.Websites, func(w home.Website) bool { return !w.Active() })
		})
	}
	if has("pages") {
		w.Go(func() { h.failed = troubled(ctx, account, c.Projects, func(p home.Project) bool { return p.Failed }) })
	}
	w.Wait()
	return h
}

// troubled counts those of a list that need a look, unread when it cannot be read.
func troubled[T any](ctx context.Context, account string, read func(context.Context, string) ([]T, error), needs func(T) bool) int {
	all, err := read(ctx, account)
	if err != nil {
		return unread
	}
	n := 0
	for _, one := range all {
		if needs(one) {
			n++
		}
	}
	return n
}

// checkup is what a health is of: an account of a session, or the session alone while it is not known which accounts it reaches.
type checkup struct {
	session *session.Session
	account string
}

// judged is the health of the account in use, once there is one, less what the user has not in the sidebar, which the home page leaves out too.
func (s *state) judged() (health, bool) {
	a, _ := s.account()
	h, ok := s.tray.health.Get()[checkup{s.session.Get(), a.ID}]
	for service, n := range map[string]*int{"tunnels": &h.down, "zones": &h.inactive, "pages": &h.failed} {
		if !s.has(service) {
			*n = leftOut
		}
	}
	return h, ok
}

func (s *state) judge(of checkup, h health) {
	if _, asked := s.tray.checked[of]; !asked {
		// The user has signed out since.
		return
	}
	all := maps.Clone(s.tray.health.GetUntracked())
	if all == nil {
		all = map[checkup]health{}
	}
	all[of] = h
	s.tray.health.Set(all)
}

// dropHealth forgets the sessions that are gone.
func (s *state) dropHealth() {
	open := slices.Collect(maps.Values(s.opened))
	gone := func(of checkup) bool {
		return of.session != s.session.GetUntracked() && !slices.Contains(open, of.session)
	}
	maps.DeleteFunc(s.tray.checked, func(of checkup, _ time.Time) bool { return gone(of) })
	all := maps.Clone(s.tray.health.GetUntracked())
	maps.DeleteFunc(all, func(of checkup, _ health) bool { return gone(of) })
	s.tray.health.Set(all)
}

// followHealth asks how the account in use is while the icon that tells of it is there, once for all windows. Each answer stands for a while, whatever the user switches meanwhile. Which account that is, the pins outside the window need too: while Cloudflare has not told, it is asked again at the same pace.
func (s *state) followHealth() {
	app := s.app
	app.Effect(func() {
		ses := s.session.Get()
		a, known := s.account()
		if ses == nil || s.lock.locked.Get() || known && (!s.tray.on.Get() || !desktop.IsAvailable(app)) {
			return
		}
		of := checkup{ses, a.ID}
		var ask func()
		ask = func() {
			app.AfterFunc(healthEvery, ask)
			if !known {
				s.learn(core.Untracked(app, s.using), ses)
				return
			}
			s.tray.checked[of] = app.Now()
			var ctx context.Context
			app.Run(func() { ctx = app.Context() })
			has := s.sidebar.GetUntracked().has
			go func() {
				h := askHealth(ctx, ses, of.account, has)
				app.Post(func() { s.judge(of, h) })
			}()
		}
		app.AfterFunc(max(0, s.tray.checked[of].Add(healthEvery).Sub(app.Now())), ask)
	})
}
