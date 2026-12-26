package workers

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
)

// The builds are asked for again this often while one of them is not over.
const (
	listEvery   = 10 * time.Second
	followEvery = 3 * time.Second
)

// buildPart is what a script's page has of Workers Builds.
type buildPart struct {
	builds *feed[Build]
	// config is nil once Cloudflare said that no repository is connected.
	config *core.Resource[*BuildConfig]
	// settings shows the settings in place of the builds.
	settings *core.Signal[bool]
	poll     *kit.Task
	stale    *core.Signal[error]
}

func newBuildPart(s *scriptPage) *buildPart {
	cx, explain := s.cx, s.buildError()
	b := &buildPart{settings: core.NewSignal(cx, false), poll: kit.NewTask(cx), stale: core.NewSignal[error](cx, nil)}
	b.builds = newFeed(s, func(ctx context.Context, account, script string, page int) ([]Build, bool, error) {
		list, more, err := s.client.Builds(ctx, account, script, page)
		return list, more, explain(err)
	}, func(b Build) string { return b.ID }, tabBuilds)
	b.config = load(s, func(ctx context.Context, account, script string) (*BuildConfig, error) {
		config, err := s.client.BuildConfig(ctx, account, script)
		if err != nil {
			if errors.Is(err, ErrNoBuilds) {
				err = nil
			}
			return nil, explain(err)
		}
		return &config, nil
	}, tabBuilds)
	going := func() bool {
		return s.tab.Get() == tabBuilds && slices.ContainsFunc(b.builds.items(), func(b Build) bool { return !b.State.Finished() })
	}
	keep(cx, b.poll, b.stale, func() { b.builds.items() })
	every(cx, listEvery, going, s.pollBuilds)
	return b
}

// buildError returns what puts a refusal of the Builds API in the user's words, for a goroutine of its own.
func (s *scriptPage) buildError() func(error) error {
	account, unconnected := errors.New(locales.UserTokenOnly(s.cx)), errors.New(locales.NoRepository(s.cx))
	return func(err error) error {
		switch {
		case UserTokenOnly(err):
			return account
		case errors.Is(err, ErrNoBuilds):
			return unconnected
		}
		return err
	}
}

func (s *scriptPage) pollBuilds() {
	var list []Build
	explain := s.buildError()
	s.build.poll.RunQuiet(func(ctx context.Context) (err error) {
		list, _, err = s.client.Builds(ctx, s.AccountID, s.name, 1)
		return explain(err)
	}, func() { s.built(list...) })
}

// built shows builds, which are the newest or known to the list, and loads what those that ended meanwhile have deployed.
func (s *scriptPage) built(builds ...Build) {
	s.build.stale.Set(nil)
	feed := s.build.builds
	c := core.Untracked(s.cx, func() chunk[Build] { c, _ := feed.first.Get(); return c })
	ended := false
	for _, b := range builds {
		if !b.State.Finished() || !slices.ContainsFunc(c.items, func(was Build) bool { return was.ID == b.ID && !was.State.Finished() }) {
			continue
		}
		ended = true
		// One that was given up is no news.
		if b.State == BuildSucceeded || b.State == BuildFailed || b.State == BuildTerminated {
			kit.TellWork(s.cx, kit.Building, b.ID, s.name, core.Untracked(s.cx, func() string { return b.title(s.cx) }), b.State != BuildSucceeded)
		}
	}
	kit.Settle(s.cx, feed.first, c.renewed(builds, feed.key))
	if ended {
		s.changed()
	}
}

// buildTab is the script's builds, or how to get some.
func (s *scriptPage) buildTab(cx *core.Scope) core.Node {
	return kit.Async[*BuildConfig]{Resource: s.build.config, IsEmpty: func(c *BuildConfig) bool { return c == nil },
		Empty: kit.Blank{Icon: lucide.GitBranch, Title: locales.NoRepository(cx), TestID: "no-repository", Action: core.VStack(core.Style{Gap: 12, AlignItems: core.AlignCenter, MaxWidth: core.Pt(360)},
			core.Text{Content: locales.ConnectText(cx), Style: ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter})},
			core.HStack(core.Style{}, kit.DashboardButton(cx, kit.DashWorker.In(s.AccountID, s.name))))},
		Then: func(cx *core.Scope, get func() *BuildConfig) core.Node {
			config := func() BuildConfig {
				if c := get(); c != nil {
					return *c
				}
				return BuildConfig{}
			}
			starting, branch := core.NewSignal(cx, false), core.NewSignal(cx, "")
			start := func() {
				branch.Set(core.Untracked(cx, config).Branch)
				starting.Set(true)
			}
			settings := s.build.settings
			return core.Group{
				kit.Bar(ui.Tabs[bool]{Label: locales.Builds(cx), Value: settings.Get, OnChange: settings.Set, TestID: "builds", Options: []ui.Option[bool]{
					{Label: locales.Builds(cx), TestID: "show-builds"}, {Value: true, Label: locales.BuildSettings(cx), TestID: "show-build-settings"}}},
					core.Spacer(), kit.New(ui.Button{Text: locales.StartBuild(cx), Icon: lucide.Play, Variant: ui.ButtonSecondary, OnPress: start, TestID: "start-build"})),
				core.Show{When: settings.Get, Then: func(cx *core.Scope) core.Node { return s.buildSettings(cx, config) }, Else: s.buildTable},
				s.startDialog(cx, starting, branch),
			}
		}}
}

func (s *scriptPage) buildTable(cx *core.Scope) core.Node {
	feed := s.build.builds
	return kit.Async[chunk[Build]]{Resource: feed.first, IsEmpty: func(c chunk[Build]) bool { return len(c.items) == 0 },
		Empty: kit.Blank{Icon: lucide.Hammer, Title: locales.NoBuilds(cx), TestID: "no-builds"},
		Then: func(cx *core.Scope, get func() chunk[Build]) core.Node {
			return core.Group{kit.Table[Build]{TestID: "build", Label: locales.Builds(cx), Rows: func() []Build { return get().items }, Key: func(b Build) string { return b.ID }, OnLoadMore: feed.more,
				OnOpen: s.openBuild,
				Columns: []kit.Column[Build]{
					{Title: locales.Build(cx), Flex: 4, Text: func(b Build) string { return b.title(cx) }},
					{Title: locales.Branch(cx), Flex: 2, Text: func(b Build) string { return b.Branch }},
					{Title: locales.Commit(cx), Width: 64, Mono: true, Text: Build.shortCommit},
					{Title: locales.Took(cx), Width: 72, End: true, Text: func(b Build) string { return tookText(cx, b.Took()) }},
					{Title: locales.Created(cx), Width: 96, End: true, Text: func(b Build) string { return kit.Ago(cx, b.Created) }},
					{Title: locales.Status(cx), Width: 104, Trailing: true, Text: func(b Build) string { return buildStateText(cx, b.State) }, Cell: func(cx *core.Scope, row func() Build) core.Node {
						return buildBadge(cx, func() BuildState { return row().State })
					}},
				}}, foot(cx, rest[Build]{feed}), kit.Trouble(cx, s.build.stale.Get, s.pollBuilds)}
		}}
}

func (s *scriptPage) openBuild(b Build) {
	s.nav.Push(route{script: s.name, build: b.ID, short: b.short()})
}

// startDialog asks which branch to build, and opens the build it starts.
func (s *scriptPage) startDialog(cx *core.Scope, open *core.Signal[bool], branch *core.Signal[string]) core.Node {
	var made Build
	return kit.Form{Open: open, Title: locales.StartBuild(cx), Action: locales.Start(cx), TestID: "start", Reload: s.build.builds.first.Refetch,
		Fields: []core.Node{
			kit.TextField(locales.Branch(cx), branch, ui.Input{Placeholder: "main", AutoFocus: true, TestID: "start-branch", Style: core.Style{FontFamily: ui.Mono, FontSize: 12}}),
			core.Text{Content: locales.StartText(cx), Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})},
		},
		Valid: func() bool { return strings.TrimSpace(branch.Get()) != "" },
		Submit: func() func(ctx context.Context) error {
			name, explain := strings.TrimSpace(branch.GetUntracked()), s.buildError()
			return func(ctx context.Context) (err error) {
				made, err = s.client.StartBuild(ctx, s.AccountID, s.name, name)
				return explain(err)
			}
		},
		Done: func() { s.begun(made) }}
}

// begun shows a build that was just started.
func (s *scriptPage) begun(b Build) {
	kit.Notify(s.page.cx, locales.BuildStarted(s.cx))
	if b.ID == "" {
		s.build.builds.first.Refetch()
		return
	}
	s.built(b)
	s.openBuild(b)
}

// title is what the build is of: its commit's first line, or else what started it.
func (b Build) title(cx *core.Scope) string {
	line, _, _ := strings.Cut(strings.TrimSpace(b.Message), "\n")
	if line = strings.TrimSpace(line); line != "" {
		return line
	}
	if source := b.sourceText(cx); source != "" {
		return source
	}
	return b.short()
}

// details is what the commit's message says below its first line.
func (b Build) details() string {
	_, rest, _ := strings.Cut(strings.TrimSpace(b.Message), "\n")
	return strings.TrimSpace(rest)
}

func (b Build) shortCommit() string { return b.Commit[:min(7, len(b.Commit))] }

// short is a name of the build that fits a title.
func (b Build) short() string {
	if b.Commit != "" {
		return b.shortCommit()
	}
	return b.ID[:min(8, len(b.ID))]
}

// sourceText is what started the build.
func (b Build) sourceText(cx *core.Scope) string {
	switch b.Source {
	case "push":
		return locales.ByPush(cx)
	case "pull_request":
		return locales.PullRequest(cx)
	case "manual":
		return locales.ByHand(cx)
	case "api":
		return "API"
	case "deploy_hook":
		if b.Hook != "" {
			return locales.ByHookNamed(cx, b.Hook)
		}
		return locales.ByHook(cx)
	}
	return b.Source
}

func buildStateText(cx *core.Scope, s BuildState) string {
	switch s {
	case BuildQueued:
		return locales.StateQueued(cx)
	case BuildInitializing, BuildRunning:
		return locales.StateBuilding(cx)
	case BuildSucceeded:
		return locales.Succeeded(cx)
	case BuildFailed:
		return locales.Failed(cx)
	case BuildSkipped:
		return locales.StateSkipped(cx)
	case BuildCancelled:
		return locales.OutcomeCanceled(cx)
	case BuildTerminated:
		return locales.StateTerminated(cx)
	case BuildStopped:
		return locales.StateStopped(cx)
	}
	return string(s)
}

func buildBadge(cx *core.Scope, state func() BuildState) core.Node {
	return ui.Badge{TextFunc: func() string { return buildStateText(cx, state()) }, VariantFunc: func() ui.BadgeVariant {
		switch s := state(); {
		case s == BuildSucceeded:
			return ui.BadgeSuccess
		case s == BuildFailed || s == BuildTerminated:
			return ui.BadgeDanger
		case !s.Finished():
			return ui.BadgeAccent
		}
		return ui.BadgeNeutral
	}}
}

// tookText is how long a build ran, empty until it ended.
func tookText(cx *core.Scope, d time.Duration) string {
	switch d = d.Round(time.Second); {
	case d == 0:
		return ""
	case d < time.Minute:
		return locales.Seconds(cx, fmt.Sprint(int(d.Seconds())))
	}
	return locales.Minutes(cx, fmt.Sprint(int(d/time.Minute)), fmt.Sprint(int(d%time.Minute/time.Second)))
}

// every runs work each d for as long as on holds and cx lasts.
func every(cx *core.Scope, d time.Duration, on func() bool, work func()) {
	running, ticks := core.NewMemo(cx, on), core.NewSignal(cx, 0)
	cx.Effect(func() {
		if !running.Get() {
			return
		}
		ticks.Get()
		cx.AfterFunc(d, func() {
			work()
			ticks.Update(func(n int) int { return n + 1 })
		})
	})
}

// keep puts each failure of t in failed, for what shows it not to come and go with every try, and forgets it when what value reads was loaded anew.
func keep(cx *core.Scope, t *kit.Task, failed *core.Signal[error], value func()) {
	cx.Effect(func() {
		value()
		failed.Set(nil)
	})
	cx.Effect(func() {
		if err := t.Err(); err != nil {
			failed.Set(err)
		}
	})
}
