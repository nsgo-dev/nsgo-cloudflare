package workers

import (
	"context"
	"regexp"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workers/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// buildPage is a build's page: what it is of, and its log, which goes on while it runs.
type buildPage struct {
	*scriptPage
	cx    *core.Scope
	id    string
	build *core.Resource[Build]
	log   *core.Resource[BuildLog]
	task  *kit.Task
	poll  *kit.Task
	stale *core.Signal[error]
}

func (p *page) build(cx *core.Scope, r route) base.NavPage {
	b := &buildPage{scriptPage: p.open[r.script], cx: cx, id: r.build, task: kit.NewTask(cx), poll: kit.NewTask(cx), stale: core.NewSignal[error](cx, nil)}
	explain := b.buildError()
	b.build = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Build, error) {
		build, err := p.client.Build(ctx, p.AccountID, r.build)
		return build, explain(err)
	})
	b.log = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (BuildLog, error) {
		log, err := b.read(ctx, BuildLog{})
		return log, explain(err)
	})
	running := func() bool { v, ok := b.build.Get(); return ok && !v.State.Finished() }
	keep(cx, b.poll, b.stale, func() { b.build.Get() })
	every(cx, followEvery, running, b.follow)
	return kit.Page{Title: locales.BuildNamed(cx, r.short), Back: func() { p.nav.Pop(1) }, TestID: "build-page", Body: kit.Async[Build]{Resource: b.build, Then: b.body}, Actions: []core.Node{
		kit.Refresh(cx, func() bool { return b.build.Loading() || b.log.Loading() }, func() {
			b.build.Refetch()
			b.log.Refetch()
		}),
		b.menu(cx),
	}}.Screen(cx)
}

// read returns the log with what it has beyond so. A build that waits for its turn may have none yet.
func (b *buildPage) read(ctx context.Context, so BuildLog) (BuildLog, error) {
	log, err := b.client.BuildLog(ctx, b.AccountID, b.id, so)
	if session.KindOf(err) == session.KindNotFound {
		return so, nil
	}
	return log, err
}

// follow asks for the build and then its log, so the log read after the build ended is the whole one.
func (b *buildPage) follow() {
	var build Build
	log := core.Untracked(b.cx, func() BuildLog { l, _ := b.log.Get(); return l })
	b.poll.RunQuiet(func(ctx context.Context) (err error) {
		if build, err = b.client.Build(ctx, b.AccountID, b.id); err != nil {
			return err
		}
		log, err = b.read(ctx, log)
		return err
	}, func() {
		b.stale.Set(nil)
		kit.Settle(b.cx, b.build, build)
		kit.Settle(b.cx, b.log, log)
		if build.State.Finished() {
			b.built(build)
		}
	})
}

func (b *buildPage) menu(cx *core.Scope) core.Node {
	is := func(what func(Build) bool) func() bool {
		return func() bool { v, ok := b.build.Get(); return ok && what(v) }
	}
	now := func() Build { return core.Untracked(b.cx, func() Build { v, _ := b.build.Get(); return v }) }
	return kit.MoreWhile(locales.More(cx),
		kit.Choice{When: is(func(v Build) bool { return !v.State.Finished() }), Item: ui.MenuItem{Text: locales.CancelBuild(cx), Icon: lucide.CircleStop, TestID: "cancel-build", OnSelect: b.cancel}},
		kit.Choice{When: is(func(v Build) bool { return v.State.Finished() }), Item: ui.MenuItem{Text: locales.RetryBuild(cx), Icon: lucide.RotateCcw, TestID: "retry-build", OnSelect: b.retry}},
		kit.Choice{When: is(func(v Build) bool { return secure(v.PullRequest) }), Item: ui.MenuItem{Text: locales.OpenPullRequest(cx), Icon: lucide.GitPullRequest, TestID: "open-pull-request", OnSelect: func() { cx.OpenURL(now().PullRequest, nil) }}},
		kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashWorker.In(b.AccountID, b.name))},
	)
}

// secure reports whether address is one to open in a browser.
func secure(address string) bool { return strings.HasPrefix(address, "https://") }

func (b *buildPage) cancel() {
	explain := b.buildError()
	b.task.Run(func(ctx context.Context) error { return explain(b.client.CancelBuild(ctx, b.AccountID, b.id)) }, b.follow)
}

func (b *buildPage) retry() {
	var made Build
	explain := b.buildError()
	b.task.Run(func(ctx context.Context) (err error) {
		made, err = b.client.RetryBuild(ctx, b.AccountID, b.name, b.id)
		return explain(err)
	}, func() {
		// The new build takes this one's place, so back leads to the list.
		b.nav.Pop(1)
		b.begun(made)
	})
}

// escapes are the sequences that colour text in a terminal.
var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// plain is a log line without what only a terminal shows.
func plain(line string) string { return escapes.ReplaceAllString(strings.TrimRight(line, "\r\n"), "") }

const (
	// logWidth is how wide what stands above the log becomes, as wide as a kit.Scroll's content.
	logWidth = 880 - 2*kit.Gutter
	// clockWidth is the page's width from which the log's lines have their times.
	clockWidth core.Points = 560
)

func (b *buildPage) body(cx *core.Scope, get func() Build) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	clock := core.NewMemo(cx, func() bool { return width.Get() >= clockWidth })
	lines := func() []BuildLine { l, _ := b.log.Get(); return l.Lines }
	line := func(i int) BuildLine {
		// The list may ask for a line of the log before a shorter one came.
		if l := lines(); i < len(l) {
			return l[i]
		}
		return BuildLine{}
	}
	code := ui.TypeCode.Merge(core.Style{FlexShrink: core.Shrink(1), FlexGrow: 1, MinWidth: core.Pt(0)})
	list := core.List{TestID: "build-log", Style: ui.FillRest, EstimatedSize: 18, Count: func() int { return len(lines()) }, Key: func(i int) any { return i },
		Header: b.summary(cx, get), Footer: core.View{Style: core.Style{Height: core.Pt(kit.Gutter)}},
		// A build that is watched at its end keeps showing the newest line.
		MaintainVisibleContentPosition: &core.VisibleContentPosition{AutoscrollToBottomThreshold: 60},
		Row: func(cx *core.Scope, r core.ListRow) core.Node {
			return core.HStack(core.Style{Gap: 12, AlignItems: core.AlignStart, Padding: core.Symmetric(0, kit.Gutter)},
				core.Show{When: clock.Get, Then: func(*core.Scope) core.Node {
					return core.Text{ContentFunc: func() string {
						if t := line(r.Index()).Time; !t.IsZero() {
							return t.Local().Format("15:04:05")
						}
						return ""
					}, Style: ui.TypeCode.Merge(core.Style{Width: core.Pt(60), FlexShrink: core.NoShrink, Color: ui.ColorFaint})}
				}},
				core.Text{ContentFunc: func() string { return plain(line(r.Index()).Text) }, Selectable: core.SelectableOn, Style: code})
		}}
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{list, kit.Trouble(cx, b.stale.Get, b.follow)}}
}

// summary is what stands above the log's lines and scrolls away with them.
func (b *buildPage) summary(cx *core.Scope, get func() Build) core.Node {
	muted := ui.TypeBody.Merge(core.Style{Color: core.ColorTextMuted})
	log := func() BuildLog { l, _ := b.log.Get(); return l }
	return core.VStack(core.Style{Gap: 20, Padding: core.Edges{Top: 16, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		core.VStack(core.Style{Gap: 8, MaxWidth: core.Pt(logWidth)},
			core.Text{ContentFunc: func() string { return get().title(cx) }, Selectable: core.SelectableOn, TestID: "build-title", Style: ui.TypeTitle},
			core.Show{When: func() bool { return get().details() != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return get().details() }, Selectable: core.SelectableOn, Style: muted}
			}},
			core.HStack(core.Style{Gap: 8, AlignItems: core.AlignCenter},
				buildBadge(cx, func() BuildState { return get().State }),
				core.Text{ContentFunc: func() string { return tookText(cx, get().Took()) }, TestID: "build-took", Style: muted},
				core.Text{ContentFunc: func() string { return kit.Ago(cx, get().Created) }, Style: muted})),
		core.View{Style: core.Style{MaxWidth: core.Pt(logWidth)}, Children: []core.Node{b.facts(cx, get)}},
		core.VStack(core.Style{Gap: 8},
			core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(28), AlignItems: core.AlignCenter},
				core.Text{Content: locales.BuildLog(cx), Role: core.RoleHeader, Style: ui.TypeLabel},
				core.Show{When: func() bool { return len(log().Lines) > 0 }, Then: func(cx *core.Scope) core.Node {
					return kit.CopyButton(cx, locales.BuildLog(cx), func() string {
						var all strings.Builder
						for _, line := range log().Lines {
							all.WriteString(plain(line.Text) + "\n")
						}
						return all.String()
					})
				}},
				core.Show{When: func() bool { return log().Cut }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.LogCut(cx), TestID: "log-cut", Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
				}}),
			kit.Async[BuildLog]{Resource: b.log, Style: core.Style{Padding: core.All(core.Zero)}, Then: func(cx *core.Scope, log func() BuildLog) core.Node {
				return core.Show{When: func() bool { return len(log().Lines) == 0 && get().State.Finished() }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.NoBuildLog(cx), TestID: "no-build-log", Style: muted}
				}}
			}}))
}

// facts are where the build comes from, what it runs and where its version answers.
func (b *buildPage) facts(cx *core.Scope, get func() Build) core.Node {
	// fact is a row that is there while it has something to say; more stands behind it.
	fact := func(title string, value func(Build) string, long bool, more func(cx *core.Scope, value func() string) core.Node) core.Node {
		text := func() string { return value(get()) }
		return core.Show{When: func() bool { return text() != "" }, Then: func(cx *core.Scope) core.Node {
			row := ui.FormRow{Title: title}
			if row.Value = text; long {
				row.Value, row.DetailFunc = nil, text
			}
			if more != nil {
				row.Control = more(cx, text)
			}
			return row
		}}
	}
	return ui.FormSection{TestID: "build-facts", Children: []core.Node{
		fact(locales.Url(cx), func(v Build) string {
			if !secure(v.PreviewURL) {
				return ""
			}
			return strings.TrimPrefix(v.PreviewURL, "https://")
		}, true, func(cx *core.Scope, host func() string) core.Node {
			return core.HStack(core.Style{Gap: 2}, kit.CopyButton(cx, locales.Url(cx), func() string { return "https://" + host() }), visit(cx, host))
		}),
		fact(locales.Branch(cx), func(v Build) string { return v.Branch }, false, nil),
		fact(locales.Commit(cx), func(v Build) string { return v.Commit }, false, func(cx *core.Scope, hash func() string) core.Node {
			return kit.CopyButton(cx, locales.Commit(cx), hash)
		}),
		fact(locales.Author(cx), func(v Build) string { return v.Author }, false, nil),
		fact(locales.StartedBy(cx), func(v Build) string { return v.sourceText(cx) }, false, nil),
		fact(locales.BuildCommand(cx), func(v Build) string { return v.BuildCommand }, true, nil),
		fact(locales.DeployCommand(cx), func(v Build) string { return v.DeployCommand }, true, nil),
		fact(locales.Created(cx), func(v Build) string { return kit.Time(cx, v.Created) }, false, nil),
	}}
}
