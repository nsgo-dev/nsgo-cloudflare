package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/apps/flaredeck/locales"
)

const (
	// statusPage is where Cloudflare tells of its incidents, and statusSummary the same for programs. Neither is part of its API, and neither gets credentials.
	statusPage    = "https://www.cloudflarestatus.com"
	statusSummary = statusPage + "/api/v2/summary.json"
	// statusEvery is how long an answer stands.
	statusEvery = 5 * time.Minute
)

// incident is one that Cloudflare is working on.
type incident struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Status string `json:"status"`
	Impact string `json:"impact"`
}

// askStatus gives the incidents that go on and touch somebody, the newest first as the page has them.
func askStatus(ctx context.Context, client *http.Client) ([]incident, error) {
	ctx, cancel := context.WithTimeout(ctx, patience)
	defer cancel()
	q, err := http.NewRequestWithContext(ctx, http.MethodGet, statusSummary, nil)
	if err != nil {
		return nil, err
	}
	r, err := client.Do(q)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK {
		return nil, errors.New(r.Status)
	}
	var summary struct {
		Incidents []incident `json:"incidents"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<20)).Decode(&summary); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(summary.Incidents, func(i incident) bool {
		return i.Name == "" || i.Impact == "none" || i.Status == "resolved" || i.Status == "postmortem"
	}), nil
}

// followStatus asks client for the incidents while the app is in front and unlocked, once the keychain has given what a proxy needs. Whether the page can be reached is no news to the user.
func (s *state) followStatus(client *http.Client) {
	app := s.app
	var due time.Time
	app.Effect(func() {
		if app.Env().Lifecycle() != core.LifecycleActive || s.lock.locked.Get() || s.loading.Get() {
			return
		}
		var ask func()
		ask = func() {
			due = app.Now().Add(statusEvery)
			app.AfterFunc(statusEvery, ask)
			var ctx context.Context
			app.Run(func() { ctx = app.Context() })
			go func() {
				incidents, err := askStatus(ctx, client)
				app.Post(func() {
					if err == nil {
						s.incidents.Set(incidents)
					}
				})
			}()
		}
		app.AfterFunc(max(0, due.Sub(app.Now())), ask)
	})
}

// news are the incidents that the user has not closed.
func (s *state) news() []incident {
	return slices.DeleteFunc(slices.Clone(s.incidents.Get()), func(i incident) bool { return slices.Contains(s.known.Get(), i.ID) })
}

// incidentBar says that Cloudflare has a problem, where the user may be looking for one of their own.
func (s *state) incidentBar(cx *core.Scope) core.Node {
	text := func() string {
		all := s.news()
		switch len(all) {
		case 0:
			return ""
		case 1:
			return locales.Incident(cx, all[0].Name)
		}
		return locales.Incidents(cx, all[0].Name, len(all)-1)
	}
	seen := func() {
		known := s.known.GetUntracked()
		for _, i := range s.incidents.GetUntracked() {
			known = append(known, i.ID)
		}
		s.known.Set(slices.Clone(known))
	}
	return core.View{Role: core.RoleStatus, TestID: "incident", Style: bar, Children: []core.Node{
		core.Icon{SVGFunc: lucide.TriangleAlert, Style: core.Style{Width: core.Pt(16), Height: core.Pt(16), Color: core.ColorWarning, FlexShrink: core.NoShrink}},
		core.Text{ContentFunc: text, MaxLines: 3, Style: ui.TypeBody.Merge(core.Style{FlexGrow: 1, FlexShrink: core.Shrink(1)})},
		ui.Link{Text: locales.StatusPage(cx), Href: statusPage, Style: core.Style{Color: ui.ColorInfo, FontSize: 13, FlexShrink: core.NoShrink, AlignSelf: core.AlignCenter}, TestID: "status-page"},
		ui.IconButton{Icon: lucide.X, Label: locales.Close(cx), OnPress: seen, TestID: "incident-close"},
	}}
}
