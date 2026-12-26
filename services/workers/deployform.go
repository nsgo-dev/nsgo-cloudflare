package workers

import (
	"cmp"
	"context"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// deployable is how many of a script's newest versions Cloudflare deploys.
const deployable = 100

// deployForm is the dialog that gives a version the traffic, or a part of it beside another, with a message for the list of deployments.
type deployForm struct {
	*scriptPage
	open   *core.Signal[bool]
	target *core.Signal[Version]
	// part is how much target gets, in percent, and rest the ID of the version that has what is left.
	part, rest, message *core.Signal[string]
	// opening counts the times it opened: its words follow what the traffic is then, and stay while it is open.
	opening *core.Signal[int]
}

func newDeployForm(s *scriptPage, cx *core.Scope) *deployForm {
	return &deployForm{scriptPage: s, open: core.NewSignal(cx, false), target: core.NewSignal(cx, Version{}), part: core.NewSignal(cx, ""), rest: core.NewSignal(cx, ""), message: core.NewSignal(cx, ""), opening: core.NewSignal(cx, 0)}
}

// edit opens the form on v: with what it has now where the traffic is split, or else with all.
func (f *deployForm) edit(v Version) {
	f.cx.Untrack(func() {
		f.target.Set(v)
		f.part.Set(strconv.FormatFloat(cmp.Or(f.share(v.ID), 100), 'f', -1, 64))
		f.rest.Set("")
		// The deployment lists the largest share first.
		for _, other := range f.current().Shares {
			if other.VersionID != v.ID {
				f.rest.Set(other.VersionID)
				break
			}
		}
		f.message.Set("")
		f.opening.Update(func(n int) int { return n + 1 })
		f.open.Set(true)
	})
}

// split opens the form on the newest of the versions that share the traffic, which is the one being tried.
func (f *deployForm) split() {
	f.edit(core.Untracked(f.cx, func() Version {
		newest := Version{}
		for _, share := range f.current().Shares {
			v := Version{ID: share.VersionID}
			if i := slices.IndexFunc(f.versions.items(), func(o Version) bool { return o.ID == v.ID }); i >= 0 {
				v = f.versions.items()[i]
			}
			if v.Number >= newest.Number {
				newest = v
			}
		}
		return newest
	}))
}

// shares is the deployment the fields say, and whether they say one.
func (f *deployForm) shares() ([]Share, bool) {
	part, err := strconv.ParseFloat(strings.Replace(strings.TrimSpace(f.part.Get()), ",", ".", 1), 64)
	hundredths := math.Round(part * 100)
	// Not a number is not within the bounds either.
	if err != nil || !(part > 0 && part <= 100) || math.Abs(part*100-hundredths) > 1e-6 {
		return nil, false
	}
	id := f.target.Get().ID
	if part == 100 {
		return []Share{{VersionID: id, Percentage: 100}}, true
	}
	return []Share{{VersionID: id, Percentage: part}, {VersionID: f.rest.Get(), Percentage: (10000 - hundredths) / 100}}, true
}

// valid reports whether the fields say another deployment than the one there is.
func (f *deployForm) valid() bool {
	shares, ok := f.shares()
	return ok && !slices.ContainsFunc(shares, func(v Share) bool { return v.VersionID == "" }) && slices.ContainsFunc(shares, func(v Share) bool { return f.share(v.VersionID) != v.Percentage })
}

// others are the versions that can have the rest: those the lists have.
func (f *deployForm) others() []ui.Option[string] {
	target := f.target.Get().ID
	var options []ui.Option[string]
	add := func(id string) {
		if id == target || slices.ContainsFunc(options, func(o ui.Option[string]) bool { return o.Value == id }) {
			return
		}
		label := f.versionName(id)
		if message := f.versionMessage(id); message != "" {
			label += " · " + message
		}
		options = append(options, ui.Option[string]{Value: id, Label: label, TestID: "rest-" + f.versionName(id)})
	}
	for _, share := range f.current().Shares {
		add(share.VersionID)
	}
	for _, v := range f.versions.items() {
		add(v.ID)
	}
	return options
}

// older reports whether a version newer than v has traffic now.
func (s *scriptPage) older(v Version) bool {
	for _, share := range s.current().Shares {
		for _, other := range s.versions.items() {
			if other.ID == share.VersionID && other.Number > v.Number {
				return true
			}
		}
	}
	return false
}

// deployVerb is what giving v the traffic is called: going back when a newer one has it now, and changing its share when it has a part.
func (s *scriptPage) deployVerb(cx *core.Scope, v Version) string {
	switch {
	case s.share(v.ID) > 0:
		return locales.ChangeTraffic(cx)
	case s.older(v):
		return locales.RollBack(cx)
	}
	return locales.DeployVersion(cx)
}

func (f *deployForm) dialog(cx *core.Scope) core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		f.opening.Get()
		v := f.target.Get()
		name := core.Untracked(cx, func() string { return f.versionName(v.ID) })
		title, action := locales.DeployTitle(cx, name), locales.DeployVersion(cx)
		switch {
		case core.Untracked(cx, func() bool { return f.share(v.ID) > 0 }):
			title = locales.TrafficOf(cx, name)
		case core.Untracked(cx, func() bool { return f.older(v) }):
			title, action = locales.RollBackTitle(cx, name), locales.RollBack(cx)
		}
		part := kit.TextField(locales.Share(cx), f.part, ui.Input{KeyboardType: core.KeyboardDecimal, TestID: "deploy-share", Invalid: func() bool { _, ok := f.shares(); return !ok }})
		part.Rule = locales.ShareRule(cx)
		split := func() bool { shares, _ := f.shares(); return len(shares) > 1 }

		// blocked is set where Cloudflare refuses because of secrets, which the user may decide on.
		blocked, message, shares := false, "", []Share(nil)
		deploy := func(force bool) func(ctx context.Context) error {
			return func(ctx context.Context) error {
				err := f.client.Deploy(ctx, f.AccountID, f.name, shares, message, force)
				if blocked = SecretsChanged(err) && !force; blocked {
					return nil
				}
				return err
			}
		}
		done := func() {
			said := locales.NowDeployed(f.cx, name)
			if len(shares) > 1 {
				said = locales.NowShares(f.cx, name, percent(f.cx, shares[0].Percentage))
			}
			kit.Notify(f.page.cx, said)
			f.changed()
		}
		return kit.Form{Open: f.open, Title: title, Action: action, TestID: "roll-back", Valid: f.valid, Reload: f.changed,
			Fields: []core.Node{
				core.Text{Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "deploy-text", ContentFunc: func() string {
					if all, ok := f.shares(); ok && len(all) > 1 && all[1].VersionID != "" {
						return locales.SplitText(cx, name, percent(cx, all[0].Percentage), f.versionName(all[1].VersionID), percent(cx, all[1].Percentage))
					}
					return locales.RollBackText(cx)
				}},
				part,
				core.Show{When: split, Then: func(cx *core.Scope) core.Node {
					// The versions come page by page, and each brings the next.
					cx.Effect(func() {
						if f.open.Get() && len(f.versions.items()) < deployable {
							f.versions.more()
						}
					})
					return core.VStack(core.Style{Gap: 6},
						kit.Field{Label: locales.Rest(cx), Control: ui.Select[string]{Label: locales.Rest(cx), OptionsFunc: f.others, Value: f.rest.Get, OnChange: f.rest.Set, Placeholder: locales.Choose(cx), Style: core.Style{Width: core.Pct(100)}, TestID: "deploy-rest",
							Searchable: true, SearchPlaceholder: locales.Find(cx), Empty: locales.NoMatch(cx)}},
						foot(cx, f.versions))
				}},
				kit.TextField(locales.Message(cx), f.message, ui.Input{TestID: "roll-back-message"}),
			},
			Submit: func() func(ctx context.Context) error {
				message = strings.TrimSpace(f.message.GetUntracked())
				shares = core.Untracked(cx, func() []Share { all, _ := f.shares(); return all })
				return deploy(false)
			},
			Done: func() {
				if !blocked {
					done()
					return
				}
				f.confirm.AskPlain(locales.SecretsTitle(f.cx, name), locales.SecretsText(f.cx), locales.DeployAnyway(f.cx), deploy(true), done)
			}}
	})
}
