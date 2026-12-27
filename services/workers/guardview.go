package workers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/access"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// guard is the dialog that puts Access in front of a script.
type guard struct {
	*scriptPage
	open *core.Signal[bool]
	// versions guards the versions' URLs alone.
	versions *core.Signal[bool]
	// policy is the ID of the policy that says who gets in, empty for everyone with an address at domain.
	policy, domain *core.Signal[string]
	policies       *core.Resource[[]access.Policy]
}

func newGuard(cx *core.Scope, s *scriptPage) *guard {
	g := &guard{scriptPage: s, open: core.NewSignal(cx, false), versions: core.NewSignal(cx, true), policy: core.NewSignal(cx, ""), domain: core.NewSignal(cx, "")}
	g.policies = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, g.open.Get() }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]access.Policy, error) {
		list, err := s.client.access.Policies(ctx, s.AccountID)
		// The others turn people away or let everyone through.
		return slices.DeleteFunc(list, func(p access.Policy) bool { return p.Action != access.Allow && p.Action != access.ServiceAuth }), err
	})
	return g
}

func (g *guard) show() {
	g.versions.Set(true)
	g.policy.Set("")
	g.domain.Set("")
	g.open.Set(true)
}

// section is the applications of Access in front of the script.
func (g *guard) section(cx *core.Scope, line core.Style) core.Node {
	missing := core.NewMemo(cx, func() bool { return access.NotEnabled(g.guards.Err()) })
	return ui.FormSection{Title: "Access", TestID: "access", Children: []core.Node{core.Dynamic(func(cx *core.Scope) core.Node {
		if missing.Get() {
			return ui.FormRow{Title: locales.NoZeroTrust(cx), TestID: "no-zero-trust", Control: kit.DashboardButton(cx, kit.DashApps.In(g.AccountID))}
		}
		return kit.Async[[]Guard]{Resource: g.guards, Style: line, Then: func(cx *core.Scope, get func() []Guard) core.Node {
			key := func(v Guard) string { return fmt.Sprint(v.App.ID, v.Scope, v.Own, v.Host) }
			own := func() bool { return slices.ContainsFunc(get(), func(v Guard) bool { return v.Own }) }
			return core.Group{core.Each(get, key, func(cx *core.Scope, item func() Guard, _ func() int) core.Node {
				return ui.FormRow{TitleFunc: func() string { return item().App.Label() }, DetailFunc: func() string { return guardText(cx, item()) }, TestID: "guard",
					Control: core.Show{When: func() bool { return item().Own }, Then: func(cx *core.Scope) core.Node {
						return ui.IconButton{Icon: lucide.ShieldOff, LabelFunc: func() string { return locales.TurnOffNamed(cx, item().App.Label()) }, OnPress: func() { g.turnOff(item()) }, TestID: "unguard"}
					}}}
			}), core.Show{When: func() bool { return !own() }, Then: func(cx *core.Scope) core.Node {
				return ui.FormRow{Title: locales.RequireSignIn(cx), Variant: ui.FormRowAccent, OnPress: g.show, TestID: "add-guard"}
			}}}
		}}.Render(cx)
	})}}
}

// guardText says what g guards and by which policies.
func guardText(cx *core.Scope, g Guard) string {
	what := g.Host
	switch {
	case g.Scope == GuardAll && g.Own:
		what = locales.WholeWorker(cx)
	case g.Scope == GuardAll:
		what = locales.EveryWorker(cx)
	case g.Scope == GuardVersions && g.Own:
		what = locales.PreviewAddresses(cx)
	case g.Scope == GuardVersions:
		what = locales.EveryVersionURL(cx)
	}
	names := make([]string, len(g.App.Policies))
	for i, p := range g.App.Policies {
		names[i] = p.Name
		if p.Action == access.Bypass {
			names[i] = locales.WithoutSignIn(cx, p.Name)
		}
	}
	if len(names) == 0 {
		names = []string{locales.NobodyIn(cx)}
	}
	return what + " · " + strings.Join(names, ", ")
}

func (g *guard) turnOff(v Guard) {
	fate := locales.GuardDeleted(g.cx, v.App.Label())
	if v.Shared {
		fate = locales.GuardStays(g.cx, v.App.Label())
	}
	title, text, done := locales.UnguardTitle(g.cx), locales.UnguardText(g.cx), locales.GuardOff(g.cx)
	if v.Opens() {
		title, text, done = locales.CloseTitle(g.cx), locales.CloseText(g.cx), locales.ExceptionRemoved(g.cx)
	}
	g.confirm.Ask(title, kit.Sentences(text, fate), locales.TurnOff(g.cx), func(ctx context.Context) error { return g.client.Unguard(ctx, g.AccountID, g.name, v.App.ID) }, func() {
		kit.Notify(g.page.cx, done)
		g.guards.Refetch()
	})
}

func (g *guard) dialog(cx *core.Scope) core.Node {
	scope := func(text string, versions bool, id string) core.Node {
		return ui.Radio{Text: text, Checked: func() bool { return g.versions.Get() == versions }, OnChange: func(bool) { g.versions.Set(versions) }, TestID: id}
	}
	options := func() []ui.Option[string] {
		out := []ui.Option[string]{{Value: "", Label: locales.EmailDomain(cx)}}
		list, _ := g.policies.Get()
		for _, p := range list {
			out = append(out, ui.Option[string]{Value: p.ID, Label: p.Name})
		}
		return out
	}
	rule := func() access.Rule {
		return access.NewRule(access.EmailDomain, strings.TrimPrefix(strings.TrimSpace(g.domain.Get()), "@"))
	}
	var made Guard
	return kit.Form{Open: g.open, Title: locales.RequireSignIn(cx), Action: locales.TurnOn(cx), TestID: "guard-form", Reload: g.guards.Refetch,
		Fields: []core.Node{
			kit.Field{Label: locales.GuardWhat(cx), Control: core.VStack(core.Style{Gap: 6},
				ui.RadioGroup{Label: locales.GuardWhat(cx), Children: []core.Node{scope(locales.PreviewAddresses(cx), true, "guard-versions"), scope(locales.WholeWorker(cx), false, "guard-all")}},
				core.Text{ContentFunc: func() string {
					if g.versions.Get() {
						return locales.NoSockets(cx)
					}
					return kit.Sentences(locales.WholeWorkerText(cx), locales.NoSockets(cx))
				}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})})},
			kit.Field{Label: locales.WhoGetsIn(cx), Control: ui.Select[string]{Label: locales.WhoGetsIn(cx), OptionsFunc: options, Value: g.policy.Get, OnChange: g.policy.Set, Style: core.Style{Width: core.Pct(100)}, TestID: "guard-policy"}},
			kit.Trouble(cx, g.policies.Err, g.policies.Refetch),
			core.Show{When: func() bool { return g.policy.Get() == "" }, Then: func(cx *core.Scope) core.Node {
				return kit.TextField(locales.EmailDomain(cx), g.domain, ui.Input{Placeholder: "example.com", TestID: "guard-domain"})
			}},
		},
		Valid: func() bool { return g.policy.Get() != "" || rule().Valid() },
		Submit: func() func(ctx context.Context) error {
			versions, who := g.versions.GetUntracked(), core.Untracked(cx, rule)
			policy := access.Policy{Name: who.Value, Action: access.Allow, Rules: access.Rules{Include: []access.Rule{who}}}
			if id := g.policy.GetUntracked(); id != "" {
				list := core.Untracked(cx, func() []access.Policy { l, _ := g.policies.Get(); return l })
				i := slices.IndexFunc(list, func(p access.Policy) bool { return p.ID == id })
				if i < 0 {
					gone := errors.New(locales.PolicyGone(cx))
					return func(context.Context) error { return gone }
				}
				policy = list[i]
			}
			return func(ctx context.Context) (err error) {
				made, err = g.client.Guard(ctx, g.AccountID, g.name, versions, policy)
				return err
			}
		},
		Done: func() {
			kit.Notify(g.page.cx, locales.GuardOn(g.cx))
			list := core.Untracked(cx, func() []Guard { l, _ := g.guards.Get(); return l })
			kit.Settle(g.cx, g.guards, append(slices.Clone(list), made))
		}}
}
