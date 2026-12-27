package main

import (
	"context"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/widget"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/console"
	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/home"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	// glanceKind is the widget of nsgo.yaml.
	glanceKind = "account"
	// glanceEvery is how long its numbers stand while the app is in front.
	glanceEvery = 15 * time.Minute
)

// glance is what the widget says of an account, as the home page counts it: its last day, and the tunnels that lost connections. What the account does not have is nil, and so are what is not in the sidebar and what could not be read, which partial tells.
type glance struct {
	of                checkup
	at                time.Time
	account           string
	websites, workers *home.Numbers
	tunnels           []home.Tunnel
	// down are the names of those among tunnels that need a look.
	down    []string
	partial bool
}

// askGlance asks how the services that has reports are, and reports whether Cloudflare told anything.
func askGlance(ctx context.Context, ses *session.Session, a session.Account, has func(service string) bool) (glance, bool) {
	c, g := home.NewClient(ses), glance{of: checkup{ses, a.ID}, account: a.Name}
	var w sync.WaitGroup
	var asked, failed atomic.Int32
	ask := func(service string, read func() error) {
		if !has(service) {
			return
		}
		asked.Add(1)
		w.Go(func() {
			if read() != nil {
				failed.Add(1)
			}
		})
	}
	ask("workers", func() error {
		l, err := c.Workers(ctx, a.ID)
		if err == nil {
			g.workers = &l.Total
		}
		return err
	})
	ask("zones", func() error {
		all, err := c.Websites(ctx, a.ID)
		all = slices.DeleteFunc(all, func(w home.Website) bool { return !w.Active() })
		if len(all) == 0 {
			return err
		}
		l, err := c.Traffic(ctx, all[:min(len(all), home.Counted)])
		if err == nil {
			g.websites = &l.Total
		}
		return err
	})
	ask("tunnels", func() error {
		all, err := c.Tunnels(ctx, a.ID)
		g.tunnels = all
		for _, t := range all {
			if t.Troubled() {
				g.down = append(g.down, t.Name)
			}
		}
		return err
	})
	w.Wait()
	g.partial = failed.Load() > 0
	return g, failed.Load() == 0 || failed.Load() < asked.Load()
}

// view is what the widget shows. Without named it has only numbers.
func (g glance) view(cx *core.Scope, named bool) widget.View {
	small := widget.Style{TextStyle: widget.Caption, Color: widget.Secondary, MaxLines: 1}
	title, below := locales.WidgetName(cx), []string(nil)
	if named {
		title = g.account + " · " + title
	}
	switch {
	case len(g.down) > 0:
		below = append(below, locales.TunnelsDown(cx, len(g.down)))
		if named {
			below = append(below, strings.Join(g.down, ", "))
		}
	case len(g.tunnels) > 0:
		below = append(below, locales.TunnelsUp(cx))
	}
	if g.partial {
		below = append(below, locales.NotAll(cx))
	}
	wide := small
	wide.FillWidth, wide.AlignItems = true, widget.AlignStart
	var numbers []widget.View
	for _, one := range []struct {
		label  string
		n      *home.Numbers
		errors func(*core.Scope, int) string
	}{{locales.Websites(cx), g.websites, locales.ServerErrors}, {locales.Workers(cx), g.workers, locales.Errors}} {
		if one.n != nil {
			numbers = append(numbers, widget.Column{Style: widget.Style{Gap: 1, FillWidth: true, AlignItems: widget.AlignStart}, Children: []widget.View{
				widget.Text{Content: one.label, Style: small},
				widget.Text{Content: kit.Count(cx, float64(one.n.Requests)), Style: widget.Style{TextStyle: widget.Title2, FontWeight: core.FontWeightBold, FontVariant: core.FontTabularNums, MaxLines: 1, MinScale: 0.6}},
				widget.Text{Content: locales.RequestsAnd(cx, int(one.n.Requests), one.errors(cx, int(one.n.Errors))), Style: small},
			}})
		}
	}
	return widget.Column{Style: widget.Style{Gap: 6, FillWidth: true, FillHeight: true, AlignItems: widget.AlignStart}, Children: []widget.View{
		// The time counts on by itself while the app does not run.
		widget.Row{Style: widget.Style{Gap: 8, FillWidth: true}, Children: []widget.View{widget.Text{Content: title, Style: wide}, widget.Date{Time: g.at, Format: widget.Relative, Style: small}}},
		widget.Spacer{},
		widget.Row{Style: widget.Style{Gap: 12, FillWidth: true, AlignItems: widget.AlignStart}, Children: numbers},
		widget.Spacer{},
		widget.Text{Content: strings.Join(below, " · "), Style: wide},
	}}
}

// followWidget keeps the numbers of the account in use on the home screen or the Mac's desktop, where the platform has widgets that a build without certificates can carry. The app asks for them itself while it is in front, so that no credentials leave the keychain for it, and the widget says how old they are. They are there for whoever has the screen before them: without names where the app locks, and not at all of a sign-in that is not to stay.
func (s *state) followWidget() {
	app := s.app
	if !widget.Available() {
		return
	}
	last := core.NewSignalFunc[*glance](app, nil, nil)
	var asked checkup
	var due time.Time
	app.Effect(func() {
		ses := s.session.Get()
		a, known := s.account()
		if !known || !s.staying() || s.lock.locked.Get() || app.Env().Lifecycle() != core.LifecycleActive {
			return
		}
		if of := (checkup{ses, a.ID}); of != asked {
			asked, due = of, time.Time{}
		}
		var ask func()
		ask = func() {
			due = app.Now().Add(glanceEvery)
			app.AfterFunc(glanceEvery, ask)
			var ctx context.Context
			app.Run(func() { ctx = app.Context() })
			has := s.sidebar.GetUntracked().has
			go func() {
				g, ok := askGlance(ctx, ses, a, has)
				app.Post(func() {
					if ok {
						g.at = app.Now()
						last.Set(&g)
					}
				})
			}()
		}
		app.AfterFunc(max(0, due.Sub(app.Now())), ask)
	})
	var before checkup
	hidden := s.lock.after.GetUntracked() > 0
	app.Effect(func() {
		if s.loading.Get() {
			return
		}
		ses, g, hide := s.session.Get(), last.Get(), s.lock.after.Get() > 0
		a, _ := s.account()
		of := checkup{ses, a.ID}
		// What an earlier run left there is of this account, until another is chosen, and has names, until they are to go.
		stale := before.session != nil && before.session != ses || before.account != "" && before.account != a.ID || hide && !hidden
		before, hidden = of, hide
		switch {
		case ses == nil || !s.staying():
			_ = widget.Update(glanceKind)
		case g != nil && g.of == of:
			e := widget.Entry{View: g.view(app, !hide)}
			if s.has("home") {
				e.URL = linkTo(a.ID, console.Place{Service: "home"})
			}
			_ = widget.Update(glanceKind, e)
		case stale:
			_ = widget.Update(glanceKind)
		}
	})
}
