package pages

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/pages/locales"
)

// followEvery is how often a deployment's page asks how its build goes.
const followEvery = 3 * time.Second

// deploymentPage is a deployment's page.
type deploymentPage struct {
	*projectPage
	cx         *core.Scope
	id         string
	deployment *core.Resource[Deployment]
	log        *core.Resource[Log]
	task       *kit.Task
	poll       *kit.Task
	stale      *core.Signal[error]
	confirm    *kit.Confirm
}

func (s *service) deployment(cx *core.Scope, r route) base.NavPage {
	p := &deploymentPage{projectPage: s.open[r.Project], cx: cx, id: r.Deployment, task: kit.NewTask(cx), poll: kit.NewTask(cx), stale: core.NewSignal[error](cx, nil), confirm: kit.NewConfirm(cx)}
	p.deployment = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Deployment, error) {
		return s.client.Deployment(ctx, s.AccountID, r.Project, r.Deployment)
	})
	p.log = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Log, error) {
		return s.client.Log(ctx, s.AccountID, r.Project, r.Deployment)
	})
	building := func() bool { d, ok := p.deployment.Get(); return ok && !d.State.Finished() }
	keep(cx, p.poll, p.stale, func() { p.deployment.Get() })
	every(cx, followEvery, building, p.follow)

	body := kit.Async[Deployment]{Resource: p.deployment, Then: p.body}
	return kit.Page{Title: r.Short, Back: s.back, TestID: "deployment-page", Body: core.Group{body, p.confirm}, Actions: []core.Node{
		core.Show{When: func() bool { d, _ := p.deployment.Get(); return d.State == Deployed }, Then: func(cx *core.Scope) core.Node {
			return ui.IconButton{Icon: lucide.ExternalLink, Label: locales.Visit(cx), TestID: "visit", OnPress: func() {
				d, _ := now(p.cx, p.deployment)
				cx.OpenURL(d.URL, nil)
			}}
		}},
		kit.Refresh(cx, func() bool { return p.deployment.Loading() || p.log.Loading() }, func() {
			p.deployment.Refetch()
			p.log.Refetch()
		}),
		p.menu(cx),
	}}.Screen(cx)
}

// follow asks for the deployment and then its log, so the log read after the build ended is the whole one.
func (p *deploymentPage) follow() {
	var d Deployment
	var log Log
	p.poll.RunQuiet(func(ctx context.Context) (err error) {
		if d, err = p.client.Deployment(ctx, p.AccountID, p.name, p.id); err != nil {
			return err
		}
		log, err = p.client.Log(ctx, p.AccountID, p.name, p.id)
		return err
	}, func() {
		p.stale.Set(nil)
		kit.Settle(p.cx, p.deployment, d)
		kit.Settle(p.cx, p.log, log)
		if d.State.Finished() {
			p.tell(d)
			p.changed()
		}
	})
}

// live reports whether production serves the deployment.
func (p *deploymentPage) live() bool {
	v, _ := p.project.Get()
	return v.Live != nil && v.Live.ID == p.id
}

// actions are what can be done with the deployment as it is.
type actions struct{ retry, rollback, remove bool }

func (p *deploymentPage) menu(cx *core.Scope) core.Node {
	can := core.NewMemo(cx, func() actions {
		d, ok := p.deployment.Get()
		project, known := p.project.Get()
		if !ok || !known {
			return actions{}
		}
		return actions{retry: project.Source != nil && d.State.Finished(), rollback: d.Environment == Production && d.State == Deployed && !p.live(), remove: !p.live()}
	})
	always := func() bool { return true }
	return kit.MoreWhile(locales.More(cx),
		kit.Choice{When: func() bool { return can.Get().retry }, Item: ui.MenuItem{Text: locales.Retry(cx), Icon: lucide.RotateCcw, TestID: "retry-deployment", OnSelect: p.retry}},
		kit.Choice{When: func() bool { return can.Get().rollback }, Item: ui.MenuItem{Text: locales.Rollback(cx), Icon: lucide.Undo2, TestID: "rollback", OnSelect: p.rollback}},
		kit.Choice{When: always, Item: kit.InDashboard(cx, kit.DashDeployment.In(p.AccountID, p.name, p.id))},
		kit.Choice{When: func() bool { return can.Get().remove }, Item: ui.MenuItem{Text: kit.DeleteLabel(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-deployment", OnSelect: p.remove}},
	)
}

func (p *deploymentPage) retry() {
	var d Deployment
	p.task.Run(func(ctx context.Context) (err error) {
		d, err = p.client.Retry(ctx, p.AccountID, p.name, p.id)
		return err
	}, func() {
		// The new deployment takes this one's place, so back leads to the list.
		p.leave()
		p.started(d)
	})
}

func (p *deploymentPage) rollback() {
	d, _ := now(p.cx, p.deployment)
	p.confirm.AskPlain(locales.RollbackTitle(p.cx), locales.RollbackText(p.cx, d.ShortID), locales.RollbackAction(p.cx),
		func(ctx context.Context) error { return p.client.Rollback(ctx, p.AccountID, p.name, p.id) },
		func() {
			kit.Notify(p.cx, locales.RolledBack(p.cx))
			p.changed()
		})
}

func (p *deploymentPage) remove() {
	d, _ := now(p.cx, p.deployment)
	text := locales.DeleteDeploymentText(p.cx, host(d.URL))
	if len(d.Aliases) > 0 {
		text = locales.DeleteAliasedText(p.cx, host(d.Aliases[0]), host(d.URL))
	}
	p.confirm.Ask(locales.DeleteDeploymentTitle(p.cx), text, kit.DeleteLabel(p.cx),
		func(ctx context.Context) error {
			return p.client.DeleteDeployment(ctx, p.AccountID, p.name, p.id, len(d.Aliases) > 0)
		},
		func() {
			kit.Notify(p.cx, locales.DeploymentDeleted(p.cx))
			p.changed()
			p.leave()
		})
}

// leave takes off the deployment's page, and the live log that may lie over it.
func (p *deploymentPage) leave() {
	p.nav.Remove(func(r route) bool { return r.Project == p.name && r.Deployment == p.id })
}

// host is a URL without the scheme every one here has.
func host(u string) string { return strings.TrimPrefix(u, "https://") }

// escapes are the sequences that colour text in a terminal.
var escapes = regexp.MustCompile("\x1b\\[[0-9;?]*[A-Za-z]")

// plain is a log line without what only a terminal shows.
func plain(line string) string { return escapes.ReplaceAllString(strings.TrimRight(line, "\r\n"), "") }

// pageWidth is how wide what stands above the log becomes, as wide as a kit.Scroll's content.
const pageWidth = 880 - 2*kit.Gutter

// clockWidth is the page's width from which the log's lines have their times.
const clockWidth core.Points = 560

func (p *deploymentPage) body(cx *core.Scope, get func() Deployment) core.Node {
	width := core.NewSignal(cx, core.Points(0))
	clock := core.NewMemo(cx, func() bool { return width.Get() >= clockWidth })
	lines := func() []LogLine { l, _ := p.log.Get(); return l.Lines }
	line := func(i int) LogLine {
		// The list may ask for a line of the log before a shorter one came.
		if l := lines(); i < len(l) {
			return l[i]
		}
		return LogLine{}
	}
	code := ui.TypeCode.Merge(core.Style{FlexShrink: core.Shrink(1), FlexGrow: 1, MinWidth: core.Pt(0)})
	list := core.List{TestID: "log", Style: ui.FillRest, EstimatedSize: 18, Count: func() int { return len(lines()) }, Key: func(i int) any { return i },
		Header: p.summary(cx, get), Footer: core.View{Style: core.Style{Height: core.Pt(kit.Gutter)}},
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
	return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{list, kit.Trouble(cx, p.stale.Get, p.follow)}}
}

// summary is what stands above the log's lines and scrolls away with them.
func (p *deploymentPage) summary(cx *core.Scope, get func() Deployment) core.Node {
	return core.VStack(core.Style{Gap: 20, Padding: core.Edges{Top: 16, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
		core.VStack(core.Style{Gap: 8, MaxWidth: core.Pt(pageWidth)},
			core.Text{ContentFunc: func() string { return get().title(cx) }, Selectable: core.SelectableOn, TestID: "message", Style: ui.TypeTitle},
			core.Show{When: func() bool { return get().details() != "" }, Then: func(*core.Scope) core.Node {
				return core.Text{ContentFunc: func() string { return get().details() }, Selectable: core.SelectableOn, TestID: "message-details", Style: mutedText}
			}},
			core.HStack(core.Style{Gap: 8},
				stateBadge(cx, func() (State, bool) { return get().State, p.live() }),
				core.Text{ContentFunc: func() string { return environmentText(cx, get().Environment) }, Style: mutedText},
				core.Text{ContentFunc: func() string { return kit.Ago(cx, get().Created) }, Style: mutedText})),
		core.Show{When: func() bool { return get().State != Skipped }, Then: func(cx *core.Scope) core.Node { return stages(cx, get) }},
		core.View{Style: core.Style{MaxWidth: core.Pt(pageWidth)}, Children: []core.Node{p.facts(cx, get)}},
		core.VStack(core.Style{Gap: 8},
			core.HStack(core.Style{Gap: 8, MinHeight: core.Pt(28)},
				core.Text{Content: locales.Log(cx), Role: core.RoleHeader, Style: ui.TypeLabel},
				core.Show{When: func() bool { l, _ := p.log.Get(); return len(l.Lines) > 0 }, Then: func(cx *core.Scope) core.Node { return p.copyLog(cx) }},
				core.Show{When: func() bool { l, _ := p.log.Get(); return l.Total > len(l.Lines) }, Then: func(cx *core.Scope) core.Node {
					return core.Text{ContentFunc: func() string {
						l, _ := p.log.Get()
						return locales.LogPart(cx, kit.Count(cx, float64(len(l.Lines))), kit.Count(cx, float64(l.Total)))
					}, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted})}
				}}),
			kit.Async[Log]{Resource: p.log, Style: core.Style{Padding: core.All(core.Zero)}, Then: func(cx *core.Scope, log func() Log) core.Node {
				return core.Show{When: func() bool { return len(log().Lines) == 0 && get().State.Finished() }, Then: func(cx *core.Scope) core.Node {
					return core.Text{Content: locales.NoLog(cx), TestID: "no-log", Style: mutedText}
				}}
			}}))
}

func (p *deploymentPage) copyLog(cx *core.Scope) core.Node {
	return ui.IconButton{Icon: lucide.Copy, Label: locales.CopyLog(cx), TestID: "copy-log", OnPress: func() {
		l, _ := now(p.cx, p.log)
		var b strings.Builder
		for _, line := range l.Lines {
			b.WriteString(plain(line.Text) + "\n")
		}
		p.cx.SetClipboard(b.String())
		kit.Notify(p.cx, locales.Copied(p.cx))
	}}
}

// facts are the deployment's addresses and where it comes from.
func (p *deploymentPage) facts(cx *core.Scope, get func() Deployment) core.Node {
	address := func(label, name string, u func() string) core.Node {
		return detail(label, detailText(func() string { return host(u()) }), kit.Shared(cx, name, u))
	}
	return ui.FormSection{Children: []core.Node{
		core.Show{When: func() bool { return get().State == Skipped }, Then: func(cx *core.Scope) core.Node {
			return detail(locales.Skipped(cx), detailText(func() string { return skipText(cx, get().SkipReason) }))
		}},
		address(locales.Url(cx), locales.Url(cx), func() string { return get().URL }),
		core.Each(func() []string { return get().Aliases }, func(a string) string { return a }, func(cx *core.Scope, a func() string, _ func() int) core.Node {
			return address(locales.Alias(cx), host(a()), a)
		}),
		core.Show{When: func() bool { return get().Branch != "" }, Then: func(cx *core.Scope) core.Node {
			return detail(locales.Branch(cx), detailText(func() string { return get().Branch }))
		}},
		core.Show{When: func() bool { return get().Commit != "" }, Then: func(cx *core.Scope) core.Node {
			return detail(locales.Commit(cx), detailHash(func() string { return get().Commit }), kit.CopyButton(cx, locales.Commit(cx), func() string { return get().Commit }))
		}},
		detail(locales.Created(cx), detailText(func() string { return kit.Time(cx, get().Created) })),
		core.Show{When: func() bool { return get().State == Deployed && !get().NoFunctions }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{Title: locales.LiveLog(cx), Variant: ui.FormRowAccent, TestID: "live-log-row", OnPress: func() {
				d := core.Untracked(cx, get)
				p.nav.Push(route{Project: p.name, Deployment: d.ID, Short: d.ShortID, Live: true})
			}}
		}},
	}}
}

func skipText(cx *core.Scope, reason string) string {
	switch reason {
	case "commit_message":
		return locales.SkipMessage(cx)
	case "preview_deployments_disabled":
		return locales.SkipPreviews(cx)
	case "production_deployments_disabled":
		return locales.SkipProduction(cx)
	case "path_config":
		return locales.SkipPaths(cx)
	case "branch_config":
		return locales.SkipBranch(cx)
	case "pages_to_workers_conversion":
		return locales.SkipConverted(cx)
	case "superseded_queued_build":
		return locales.SkipSuperseded(cx)
	}
	return reason
}

func stageText(cx *core.Scope, name string) string {
	switch name {
	case "queued":
		return locales.StageQueued(cx)
	case "initialize":
		return locales.StageInitialize(cx)
	case "clone_repo":
		return locales.StageClone(cx)
	case "build":
		return locales.StageBuild(cx)
	case "deploy":
		return locales.StageDeploy(cx)
	}
	return name
}

// took is how long a stage ran, empty until it ended.
func (s Stage) took(cx *core.Scope) string {
	if s.Started.IsZero() || s.Ended.IsZero() || s.Status == "idle" || s.Status == "skipped" {
		return ""
	}
	d := max(s.Ended.Sub(s.Started), 0).Round(time.Second)
	if d < time.Minute {
		return locales.Seconds(cx, fmt.Sprint(int(d.Seconds())))
	}
	return locales.Minutes(cx, fmt.Sprint(int(d/time.Minute)), fmt.Sprint(int(d%time.Minute/time.Second)))
}

// stages are the deployment's steps side by side, each with how it went.
func stages(cx *core.Scope, get func() Deployment) core.Node {
	return core.View{TestID: "stages", Style: core.Style{Direction: core.Row, MaxWidth: core.Pt(pageWidth)}, Children: []core.Node{
		core.Each(func() []Stage { return get().Stages }, func(s Stage) string { return s.Name }, func(cx *core.Scope, stage func() Stage, _ func() int) core.Node {
			status := core.NewMemo(cx, func() string { return stage().Status })
			return core.View{TestIDFunc: func() string { return "stage-" + stage().Name + "-" + stage().Status }, Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(0), FlexShrink: core.Shrink(1), MinWidth: core.Pt(0), AlignItems: core.AlignCenter, Gap: 4}, Children: []core.Node{
				core.Dynamic(func(cx *core.Scope) core.Node { return stageIcon(status.Get()) }),
				core.Text{ContentFunc: func() string { return stageText(cx, stage().Name) }, MaxLines: 1, Style: ui.TypeCaption},
				core.Text{ContentFunc: func() string { return stage().took(cx) }, MaxLines: 1, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, MinHeight: core.Pt(16)})},
			}}
		}),
	}}
}

func stageIcon(status string) core.Node {
	icon, color := lucide.CircleDashed, core.Color(ui.ColorFaint)
	switch status {
	case "active":
		return ui.Spinner{Size: 18}
	case "success":
		icon, color = lucide.CircleCheck, core.ColorSuccess
	case "failure":
		icon, color = lucide.CircleX, core.ColorDanger
	case "canceled", "skipped":
		icon, color = lucide.CircleMinus, core.ColorTextMuted
	}
	return core.Icon{SVGFunc: icon, Style: core.Style{Width: core.Pt(18), Height: core.Pt(18), Color: color}}
}
