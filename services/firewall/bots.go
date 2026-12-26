package firewall

import (
	"context"
	"slices"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/firewall/locales"
)

// botsTab is what the zone does about automated visitors. A setting changes at once, and goes back with Cloudflare's reason when that refuses it.
type botsTab struct {
	p    *page
	bots *core.Resource[Bots]
	task *kit.Task
}

func newBotsTab(p *page) *botsTab {
	return &botsTab{p: p, task: kit.NewTask(p.cx), bots: core.NewResource(p.cx, p.when(tabBots), func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Bots, error) {
		return p.client.Bots(ctx, p.ZoneID)
	})}
}

func (b *botsTab) now() Bots { v, _ := b.bots.Get(); return v }

// change sends what set sets, and shows it at once.
func (b *botsTab) change(set func(*Bots)) {
	cx := b.p.cx
	if core.Untracked(cx, b.task.Busy) {
		return
	}
	was := core.Untracked(cx, b.now)
	var ask, saved Bots
	next := was
	set(&ask)
	set(&next)
	b.bots.Mutate(next)
	b.task.Run(func(ctx context.Context) (err error) {
		if saved, err = b.p.client.SetBots(ctx, b.p.ZoneID, ask); err != nil {
			// Cloudflare may have saved it all the same, when only its answer was lost.
			cx.Post(func() { b.bots.Mutate(was); b.bots.Refetch() })
		}
		return err
	}, func() { kit.Settle(cx, b.bots, saved) })
}

// while shows a row as long as is holds for the zone's settings.
func (b *botsTab) while(is func(Bots) bool, row core.Node) core.Node {
	return core.Show{When: func() bool { return is(b.now()) }, Then: func(*core.Scope) core.Node { return row }}
}

// toggle is a row with a switch over the setting that of points to, for a zone that has it.
func (b *botsTab) toggle(title string, detail func(Bots) string, testID string, of func(*Bots) **bool) core.Node {
	value := func(v Bots) *bool { return *of(&v) }
	row := ui.FormRow{Title: title, TestID: testID + "-row", Control: ui.Switch{Label: title, TestID: testID, Disabled: b.task.Busy,
		Checked: func() bool { on := value(b.now()); return on != nil && *on }, OnChange: func(on bool) { b.change(func(v *Bots) { *of(v) = &on }) }}}
	if detail != nil {
		row.DetailFunc = func() string { return detail(b.now()) }
	}
	return b.while(func(v Bots) bool { return value(v) != nil }, row)
}

// choice is a row with a menu of what happens to a kind of visitor, for a zone that has the setting that of points to. An action that is none of actions, set by the API, shows as it is.
func (b *botsTab) choice(cx *core.Scope, title string, detail func(Bots) string, testID string, of func(*Bots) *string, actions ...string) core.Node {
	value := func(v Bots) string { return *of(&v) }
	options := func() []ui.Option[string] {
		list := actions
		if now := value(b.now()); !slices.Contains(list, now) {
			list = append(slices.Clone(list), now)
		}
		options := make([]ui.Option[string], len(list))
		for i, a := range list {
			options[i] = ui.Option[string]{Value: a, Label: botActionText(cx, a)}
		}
		return options
	}
	row := ui.FormRow{Title: title, TestID: testID + "-row", Control: ui.Select[string]{OptionsFunc: options, Value: func() string { return value(b.now()) }, OnChange: func(a string) { b.change(func(v *Bots) { *of(v) = a }) },
		Label: title, Disabled: b.task.Busy, Style: core.Style{Width: core.Pt(190)}, TestID: testID}}
	if detail != nil {
		row.DetailFunc = func() string { return detail(b.now()) }
	}
	return b.while(func(v Bots) bool { return value(v) != "" }, row)
}

func botActionText(cx *core.Scope, action string) string {
	switch action {
	case AllowAI:
		return locales.Allow(cx)
	case BlockOnAds:
		return locales.BlockOnAds(cx)
	case Disallow:
		return locales.Disallow(cx)
	}
	return actionText(cx, action)
}

func (b *botsTab) view(cx *core.Scope) core.Node {
	always := func(text string) func(Bots) string { return func(Bots) string { return text } }
	return kit.Async[Bots]{Resource: b.bots, Then: func(cx *core.Scope, _ func() Bots) core.Node {
		// Bot Fight Mode goes with the Free plan alone, but one that was on stays on after an upgrade, beside what takes its place.
		fights := func(v Bots) bool { return v.FightMode != nil && (*v.FightMode || !v.Super()) }
		return kit.Scroll(
			b.while(fights, ui.FormSection{Children: []core.Node{
				b.toggle(locales.FightMode(cx), func(v Bots) string {
					if v.Super() {
						return locales.FightModeLeft(cx)
					}
					return locales.FightModeText(cx)
				}, "fight-mode", func(v *Bots) **bool { return &v.FightMode }),
			}}),
			b.while(Bots.Super, ui.FormSection{Title: locales.SuperFightMode(cx), Children: []core.Node{
				b.choice(cx, locales.Definitely(cx), always(locales.DefinitelyText(cx)), "bots-definitely", func(v *Bots) *string { return &v.Definitely }, AllowBots, ManagedChallenge, Block),
				b.choice(cx, locales.Likely(cx), nil, "bots-likely", func(v *Bots) *string { return &v.Likely }, AllowBots, ManagedChallenge, Block),
				b.choice(cx, locales.Verified(cx), nil, "bots-verified", func(v *Bots) *string { return &v.Verified }, AllowBots, Block),
				b.toggle(locales.StaticFiles(cx), always(locales.StaticFilesText(cx)), "bots-static", func(v *Bots) **bool { return &v.Static }),
				b.toggle(locales.WordPress(cx), nil, "bots-wordpress", func(v *Bots) **bool { return &v.WordPress }),
				b.toggle(locales.Detections(cx), nil, "bots-javascript", func(v *Bots) **bool { return &v.JavaScript }),
			}}),
			ui.FormSection{Title: locales.Ai(cx), Children: []core.Node{
				b.choice(cx, locales.AiSearch(cx), nil, "ai-search", func(v *Bots) *string { return &v.Search }, AllowAI, BlockOnAds, Block),
				b.choice(cx, locales.AiAgents(cx), nil, "ai-agents", func(v *Bots) *string { return &v.Agents }, AllowAI, BlockOnAds, Block),
				b.choice(cx, locales.AiTraining(cx), func(v Bots) string {
					switch {
					case v.Training != Disallow || v.PreferenceSync == nil:
						return ""
					case *v.PreferenceSync:
						return locales.SyncBlocks(cx)
					}
					return locales.NeedsSync(cx)
				}, "ai-training", func(v *Bots) *string { return &v.Training }, AllowAI, Disallow, BlockOnAds, Block),
				b.toggle(locales.Sync(cx), always(locales.SyncText(cx)), "ai-sync", func(v *Bots) **bool { return &v.PreferenceSync }),
				b.toggle(locales.Labyrinth(cx), always(locales.LabyrinthText(cx)), "ai-labyrinth", func(v *Bots) **bool { return &v.Labyrinth }),
				// What the rows above took the place of shows where it is the only one or still does something, so that nothing is blocked without a word.
				b.while(func(v Bots) bool { return v.Training == "" || v.AIBots != AllowAI }, b.choice(cx, locales.AiBots(cx), nil, "ai-bots", func(v *Bots) *string { return &v.AIBots }, AllowAI, BlockOnAds, Block)),
				b.while(func(v Bots) bool { return v.PreferenceSync == nil || v.ManagedRobots != nil && *v.ManagedRobots }, b.toggle(locales.ManagedRobots(cx), nil, "ai-robots", func(v *Bots) **bool { return &v.ManagedRobots })),
			}},
		)
	}}
}
