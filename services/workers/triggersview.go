package workers

import (
	"context"
	"errors"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// triggers is what leads to the script: its addresses and its schedule.
func (s *scriptPage) triggers(cx *core.Scope) core.Node {
	line := core.Style{MinHeight: core.Pt(56)}
	registering, attaching, routing, scheduling := core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, false), core.NewSignal(cx, false)
	looking, renaming := core.NewSignal(cx, false), core.NewSignal(cx, false)
	old := core.NewSignal(cx, "")
	text := core.NewSignal(cx, "")
	// ask opens a dialog of one field, which starts as value.
	ask := func(open *core.Signal[bool], value string) {
		text.Set(value)
		open.Set(true)
	}
	add := func(id, title string, press func()) core.Node {
		return ui.FormRow{Title: title, Variant: ui.FormRowAccent, OnPress: press, TestID: id}
	}
	notZone := locales.NoZone(cx)
	guard := newGuard(cx, s)
	return core.Group{
		kit.Scroll(
			ui.FormSection{Title: "workers.dev", TestID: "workers-dev", Children: []core.Node{
				kit.Async[WorkersDev]{Resource: s.dev, Style: line, Then: func(cx *core.Scope, get func() WorkersDev) core.Node {
					return core.Show{When: func() bool { return get().Subdomain != "" },
						Then: func(cx *core.Scope) core.Node { return s.devRows(cx, get, renaming) },
						Else: func(cx *core.Scope) core.Node {
							return add("register", locales.Register(cx), func() { ask(registering, "") })
						}}
				}}.Render(cx)}},
			guard.section(cx, line),
			ui.FormSection{Title: locales.CustomDomains(cx), TestID: "domains", Children: []core.Node{
				kit.Async[[]Domain]{Resource: s.domains, Style: line, Then: func(cx *core.Scope, get func() []Domain) core.Node {
					return core.Group{core.Each(get, func(d Domain) string { return d.ID }, func(cx *core.Scope, item func() Domain, _ func() int) core.Node {
						leads := func() bool { return item().Enabled }
						return ui.FormRow{TitleFunc: func() string { return item().Hostname }, DetailFunc: func() string {
							if leads() {
								return ""
							}
							return locales.PreviewsOnly(cx)
						}, TestID: "domain", Control: core.HStack(core.Style{Gap: 2},
							core.Show{When: leads, Then: func(cx *core.Scope) core.Node { return visit(cx, func() string { return item().Hostname }) }},
							s.remove(cx, func() string { return item().Hostname }, func() {
								d := item()
								s.confirm.Ask(locales.DetachTitle(s.cx, d.Hostname), locales.DetachText(s.cx), kit.DeleteLabel(s.cx),
									func(ctx context.Context) error { return s.client.DetachDomain(ctx, s.AccountID, d.ID) }, s.settled(s.domains))
							}))}
					}), add("add-domain", locales.AddDomain(cx), func() { ask(attaching, "") })}
				}}.Render(cx)}},
			ui.FormSection{Title: locales.Routes(cx), TestID: "routes", Children: []core.Node{
				kit.Async[[]Route]{Resource: s.routes, Style: line, Then: func(cx *core.Scope, get func() []Route) core.Node {
					return core.Group{core.Each(get, func(r Route) string { return r.ID }, func(cx *core.Scope, item func() Route, _ func() int) core.Node {
						return ui.FormRow{TitleFunc: func() string { return item().Pattern }, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, TestID: "route", Control: s.remove(cx, func() string { return item().Pattern }, func() {
							r := item()
							s.confirm.Ask(locales.DeleteRouteTitle(s.cx), locales.DeleteRouteText(s.cx, r.Pattern), kit.DeleteLabel(s.cx),
								func(ctx context.Context) error { return s.client.DeleteRoute(ctx, s.AccountID, r) }, s.settled(s.routes))
						})}
					}), add("add-route", locales.AddRoute(cx), func() { ask(routing, "") })}
				}}.Render(cx)}},
			ui.FormSection{Title: locales.Crons(cx), TestID: "crons", Children: []core.Node{
				kit.Async[[]string]{Resource: s.crons, Style: line, Then: func(cx *core.Scope, get func() []string) core.Node {
					edit := func(cron string) {
						old.Set(cron)
						ask(scheduling, cron)
					}
					return core.Group{core.Each(get, func(c string) string { return c }, func(cx *core.Scope, item func() string, _ func() int) core.Node {
						return kit.Row(ui.FormRow{TitleFunc: item, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, DetailFunc: func() string { return s.lastRun(cx, item()) }, OnPress: func() { edit(item()) }, TestID: "cron"})
					}), core.Show{When: func() bool { runs, _ := s.runs.Get(); return len(get())+len(runs) > 0 }, Then: func(cx *core.Scope) core.Node {
						return ui.FormRow{Title: locales.PastRuns(cx), OnPress: func() { looking.Set(true) }, TestID: "show-runs"}
					}}, add("add-cron", locales.AddCron(cx), func() { edit("") })}
				}}.Render(cx)}},
		),
		s.pastRuns(cx, looking),
		guard.dialog(cx),
		s.ask(cx, "register-form", registering, text, locales.Register(cx), locales.Subdomain(cx), "acme", locales.RegisterText(cx), nil, func(ctx context.Context, name string) error {
			return s.client.RegisterSubdomain(ctx, s.AccountID, name)
		}, s.dev.Refetch),
		s.renameSubdomain(cx, renaming),
		s.ask(cx, "domain-form", attaching, text, locales.AddDomain(cx), locales.Hostname(cx), "app.example.com", "", nil, func(ctx context.Context, hostname string) error {
			_, err := s.client.AttachDomain(ctx, s.AccountID, s.name, hostname)
			return zoneError(err, notZone)
		}, s.domains.Refetch),
		s.ask(cx, "route-form", routing, text, locales.AddRoute(cx), locales.Pattern(cx), "example.com/api/*", "", nil, func(ctx context.Context, pattern string) error {
			return zoneError(s.client.AddRoute(ctx, s.AccountID, s.name, pattern), notZone)
		}, s.routes.Refetch),
		core.Dynamic(func(cx *core.Scope) core.Node {
			was := old.Get()
			title, remove := locales.AddCron(cx), core.Node(nil)
			if was != "" {
				title = locales.EditCron(cx)
				remove = ui.Button{Text: kit.DeleteLabel(cx), Variant: ui.ButtonDanger, TestID: "cron-delete", OnPress: func() {
					scheduling.Set(false)
					s.confirm.Ask(locales.DeleteCronTitle(s.cx), locales.DeleteCronText(s.cx, was), kit.DeleteLabel(s.cx),
						func(ctx context.Context) error { return s.client.ReplaceCron(ctx, s.AccountID, s.name, was, "") }, s.settled(s.crons))
				}}
			}
			return s.ask(cx, "cron-form", scheduling, text, title, locales.CronExpression(cx), "*/30 * * * *", locales.CronText(cx), remove, func(ctx context.Context, cron string) error {
				return s.client.ReplaceCron(ctx, s.AccountID, s.name, was, cron)
			}, s.crons.Refetch)
		}),
	}
}

func zoneError(err error, text string) error {
	if errors.Is(err, ErrNoZone) {
		return errors.New(text)
	}
	return err
}

// ask is a dialog of one field kept in value, which work sends.
func (s *scriptPage) ask(cx *core.Scope, id string, open *core.Signal[bool], value *core.Signal[string], title, label, example, help string, danger core.Node, work func(ctx context.Context, value string) error, done func()) core.Node {
	fields := []core.Node{kit.TextField(label, value, ui.Input{Placeholder: example, TestID: id + "-field", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}})}
	if help != "" {
		fields = append(fields, core.Text{Content: help, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})
	}
	return kit.Form{Open: open, Title: title, TestID: id, Danger: danger, Fields: fields,
		Valid: func() bool { return strings.TrimSpace(value.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			v := strings.TrimSpace(value.GetUntracked())
			return func(ctx context.Context) error { return work(ctx, v) }
		},
		Done: func() {
			kit.Notify(s.page.cx, locales.TriggersSaved(s.cx))
			done()
		},
		Reload: done}
}

// settled says that a trigger is gone and loads what is left.
func (s *scriptPage) settled(of loader) func() {
	return func() {
		kit.Notify(s.page.cx, locales.TriggersSaved(s.cx))
		of.Refetch()
	}
}

// remove is a row's button that deletes what name returns.
func (s *scriptPage) remove(cx *core.Scope, name func() string, press func()) core.Node {
	return ui.IconButton{Icon: lucide.Trash, LabelFunc: func() string { return locales.DeleteNamed(cx, name()) }, OnPress: press, TestID: "remove"}
}

// visit opens host in the browser.
func visit(cx *core.Scope, host func() string) core.Node {
	return ui.IconButton{Icon: lucide.ExternalLink, LabelFunc: func() string { return locales.OpenNamed(cx, host()) }, TestID: "visit", OnPress: func() { cx.OpenURL("https://"+host(), nil) }}
}

// devRows are the switches of the script's workers.dev address and its previews', and the account's name in them, which renaming asks to change.
func (s *scriptPage) devRows(cx *core.Scope, get func() WorkersDev, renaming *core.Signal[bool]) core.Node {
	set := func(enabled, previews *bool) {
		var now WorkersDev
		s.task.Run(func(ctx context.Context) (err error) {
			now, err = s.client.SetWorkersDev(ctx, s.AccountID, s.name, enabled, previews)
			return err
		}, func() { kit.Settle(s.cx, s.dev, now) })
	}
	host := func() string { return get().Host(s.name) }
	return core.Group{
		ui.FormRow{TitleFunc: host, TestID: "dev", Control: core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
			core.Show{When: func() bool { return get().Enabled }, Then: func(cx *core.Scope) core.Node { return visit(cx, host) }},
			ui.Switch{Label: "workers.dev", Checked: func() bool { return get().Enabled }, Disabled: s.task.Busy, OnChange: func(on bool) { set(&on, nil) }, TestID: "dev-enabled"})},
		ui.FormRow{Title: locales.PreviewAddresses(cx), Control: ui.Switch{Label: locales.PreviewAddresses(cx), Checked: func() bool { return get().Previews }, Disabled: s.task.Busy, OnChange: func(on bool) { set(nil, &on) }, TestID: "dev-previews"}},
		ui.FormRow{Title: locales.Subdomain(cx), DetailFunc: func() string { return get().Subdomain + ".workers.dev" }, TestID: "subdomain",
			Control: ui.Button{Text: locales.ChangeSubdomain(cx), Variant: ui.ButtonSecondary, Size: ui.SizeSmall, OnPress: func() { renaming.Set(true) }, TestID: "change-subdomain"}},
	}
}

// renameSubdomain asks for the account's new name before ".workers.dev".
func (s *scriptPage) renameSubdomain(cx *core.Scope, open *core.Signal[bool]) core.Node {
	name := core.NewSignal(cx, "")
	cx.Effect(func() {
		if open.Get() {
			name.Set("")
		}
	})
	now := func() string { dev, _ := s.dev.Get(); return dev.Subdomain }
	typed := func() string { return strings.ToLower(strings.TrimSpace(name.Get())) }
	return kit.Form{Open: open, Title: locales.ChangeSubdomainTitle(cx), Action: locales.ChangeSubdomain(cx), TestID: "subdomain-form", Reload: s.dev.Refetch,
		Fields: []core.Node{
			core.Text{ContentFunc: func() string { return locales.ChangeSubdomainText(cx, now()+".workers.dev") }, Style: ui.TypeBody},
			kit.TextField(locales.NewSubdomain(cx), name, ui.Input{Placeholder: "acme", AutoFocus: true, NoAutoCorrect: true, AutoCapitalize: core.AutoCapitalizeNone, TestID: "subdomain-name",
				Invalid: func() bool { return typed() != "" && !ValidSubdomain(typed()) }, Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			core.Text{ContentFunc: func() string {
				if !ValidSubdomain(typed()) {
					return locales.SubdomainRule(cx)
				}
				return WorkersDev{Subdomain: typed()}.Host(s.name)
			}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		},
		Valid: func() bool { return ValidSubdomain(typed()) && typed() != now() },
		Submit: func() func(ctx context.Context) error {
			was, next := core.Untracked(cx, now), core.Untracked(cx, typed)
			changed, taken, lost := locales.SubdomainChanged(cx), locales.SubdomainTaken(cx), locales.SubdomainLost(cx)
			return func(ctx context.Context) error {
				err := s.client.ChangeSubdomain(ctx, s.AccountID, was, next)
				switch {
				case errors.Is(err, ErrSubdomainChanged):
					return errors.New(changed)
				case errors.Is(err, ErrSubdomainTaken):
					return errors.New(taken)
				case errors.Is(err, ErrSubdomainLost):
					return errors.New(lost)
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(s.page.cx, locales.TriggersSaved(s.cx))
			s.dev.Refetch()
			// Their addresses have the name too.
			s.previews.Refetch()
		}}
}
