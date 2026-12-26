package aisearch

import (
	"context"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/i18n"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/aisearch/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

const (
	tabOverview   = "overview"
	tabItems      = "items"
	tabPlayground = "playground"
)

// instancePage is the page of an instance.
type instancePage struct {
	*page
	cx       *core.Scope
	ref      Ref
	tab      *core.Signal[string]
	instance *core.Resource[Instance]
	stats    *core.Resource[Stats]
	jobs     *core.Resource[[]Job]
	syncing  *kit.Task

	// items are the loaded ones of query, and wanted how many a reload is to bring back.
	items  *core.Resource[ItemPage]
	query  *core.Signal[ItemQuery]
	wanted atomic.Int64
	more   *kit.Task
	// item is the one whose dialog shows while asked holds, and log what happened to it.
	item  *core.Signal[Item]
	asked *core.Signal[bool]
	log   *core.Resource[[]Event]
}

func (p *page) instancePage(cx *core.Scope, first Instance) base.NavPage {
	r := first.Ref
	x := &instancePage{page: p, cx: cx, ref: r, tab: core.NewSignal(cx, tabOverview), syncing: kit.NewTask(cx), query: core.NewSignal(cx, ItemQuery{}), more: kit.NewTask(cx), item: core.NewSignal(cx, Item{}), asked: core.NewSignal(cx, false)}
	words := locales.For(cx)
	x.instance = core.NewResourceWithValue(cx, first, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Instance, error) {
		i, err := p.client.Get(ctx, p.AccountID, r)
		return i, explained(words, err)
	})
	x.stats = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Stats, error) {
		s, err := p.client.Stats(ctx, p.AccountID, r)
		return s, explained(words, err)
	})
	x.jobs = core.NewResource(cx, func() (struct{}, bool) { return struct{}{}, first.Type != "" }, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Job, error) {
		list, err := p.client.Jobs(ctx, p.AccountID, r)
		return list, explained(words, err)
	})
	seen := false
	x.items = core.NewResource(cx, func() (ItemQuery, bool) {
		seen = seen || x.tab.Get() == tabItems
		return x.query.Get(), seen
	}, func(ctx context.Context, q ItemQuery, _ core.ResourceInfo) (ItemPage, error) {
		all, err := x.read(ctx, q, int(x.wanted.Load()))
		return all, explained(words, err)
	})
	x.log = core.NewResource(cx, func() (string, bool) { return x.item.Get().ID, x.asked.Get() }, func(ctx context.Context, item string, _ core.ResourceInfo) ([]Event, error) {
		return p.client.Log(ctx, p.AccountID, r, item)
	})
	core.Watch(cx, x.active, func(job string) {
		if job != "" {
			x.poll(job, 2*time.Second)
		}
	})
	g := p.playgrounds[r]
	if g == nil {
		p.cx.Run(func() { g = newPlayground(p, r) })
		p.playgrounds[r] = g
	}

	menu := core.NewSignal(cx, false)
	shows := func(tab string) func() bool { return func() bool { return x.tab.Get() == tab } }
	body := core.VStack(ui.FillRest,
		kit.Bar(ui.Tabs[string]{Variant: ui.TabsSegmented, Value: x.tab.Get, OnChange: x.tab.Set, Label: locales.Section(cx), TestID: "tabs", Options: []ui.Option[string]{
			{Value: tabOverview, Label: locales.Overview(cx), TestID: "tab-overview"},
			{Value: tabItems, Label: locales.Items(cx), TestID: "tab-items"},
			{Value: tabPlayground, Label: locales.Playground(cx), TestID: "tab-playground"},
		}}),
		core.Show{When: shows(tabOverview), Then: x.overview},
		core.Show{When: shows(tabItems), Then: x.itemsTab},
		core.Show{When: shows(tabPlayground), Then: g.render},
	)
	actions := []core.Node{
		core.Show{When: shows(tabPlayground), Then: g.clearButton, Else: func(cx *core.Scope) core.Node {
			return kit.Refresh(cx, func() bool { return x.instance.Loading() || x.stats.Loading() || x.jobs.Loading() || x.items.Loading() }, x.reload)
		}},
		kit.More(menu, locales.More(cx), kit.InDashboard(cx, kit.DashAISearch.In(p.AccountID)), ui.MenuItem{Text: locales.DeleteInstance(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-instance", OnSelect: x.remove}),
	}
	if first.Type != "" {
		actions = append(actions, ui.Button{Text: locales.SyncNow(cx), Icon: lucide.RefreshCw, Busy: x.syncing.Busy, Disabled: func() bool { return x.active() != "" }, OnPress: x.sync, TestID: "sync"})
	}
	return kit.Page{Title: r.ID, Back: func() { p.nav.Pop(1) }, TestID: "instance-page", Body: core.Group{body, x.itemDialog(cx)}, Actions: actions}.Screen(cx)
}

// reload reads again what the page shows, the items as far as they were loaded.
func (x *instancePage) reload() {
	now, _ := x.loaded()
	x.wanted.Store(int64(len(now.Items)))
	x.instance.Refetch()
	x.stats.Refetch()
	x.jobs.Refetch()
	x.items.Refetch()
}

// active is the ID of the sync that goes on, empty while none does.
func (x *instancePage) active() string {
	list, _ := x.jobs.Get()
	if len(list) > 0 && list[0].Active {
		return list[0].ID
	}
	return ""
}

func (x *instancePage) sync() {
	var made Job
	words := locales.For(x.cx)
	x.syncing.Run(func(ctx context.Context) (err error) {
		made, err = x.client.Sync(ctx, x.AccountID, x.ref)
		return explained(words, err)
	}, func() {
		list := core.Untracked(x.cx, func() []Job { list, _ := x.jobs.Get(); return slices.Clone(list) })
		kit.Settle(x.cx, x.jobs, append([]Job{made}, slices.DeleteFunc(list, func(j Job) bool { return j.ID == made.ID })...))
	})
}

// slowest is the longest between two looks at a sync that goes on.
const slowest = 15 * time.Second

// poll looks after wait how the sync job does, and shows what it brought once it has ended.
func (x *instancePage) poll(job string, wait time.Duration) {
	x.cx.Run(func() {
		ctx := x.cx.Context()
		x.cx.AfterFunc(wait, func() {
			if core.Untracked(x.cx, x.active) != job {
				return
			}
			go func() {
				// By its ID, as the list ends after its first page.
				now, err := x.client.Job(ctx, x.AccountID, x.ref, job)
				var stats Stats
				if err == nil {
					stats, err = x.client.Stats(ctx, x.AccountID, x.ref)
				}
				x.cx.Post(func() {
					if core.Untracked(x.cx, x.active) != job {
						return
					}
					if err == nil {
						x.stats.Mutate(stats)
					}
					wait := min(2*wait, slowest)
					switch kind := session.KindOf(err); {
					// The list says whether the job is gone or was only just made.
					case codeOf(err) == codeNoJob:
						x.jobs.Refetch()
						x.poll(job, wait)
					// An instance that is gone, or no longer this token's to read, has no news: loading it again says so.
					case kind == session.KindNotFound, kind == session.KindForbidden, kind == session.KindSignedOut:
						x.reload()
					case err == nil && !now.Active:
						list := core.Untracked(x.cx, func() []Job { list, _ := x.jobs.Get(); return slices.Clone(list) })
						list[0] = now
						x.jobs.Mutate(list)
						x.reload()
					default:
						x.poll(job, wait)
					}
				})
			}()
		})
	})
}

// overview is how the instance is, and what it is made of.
func (x *instancePage) overview(cx *core.Scope) core.Node {
	return kit.Async[Instance]{Resource: x.instance, Then: func(cx *core.Scope, get func() Instance) core.Node {
		// What an instance is made from never changes.
		made := core.Untracked(cx, get)
		source := core.Node(ui.FormRow{Title: locales.Content(cx), Value: func() string { return typeName(cx, made.Type) }})
		if made.Source != "" {
			source = kit.Value(cx, typeName(cx, made.Type), func() string { return made.Source })
		}
		sections := []core.Node{ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.State(cx), TestID: "state", Value: func() string { return stateText(cx, get()) }}, source}}}
		if made.Type != "" {
			sections = append(sections, ui.FormSection{Title: locales.Syncs(cx), Children: []core.Node{
				ui.FormRow{Title: locales.LastSync(cx), TestID: "last-sync", Value: func() string { return x.lastSync(cx) }},
				core.Show{When: func() bool { return get().Interval > 0 }, Then: func(cx *core.Scope) core.Node {
					return ui.FormRow{Title: locales.Interval(cx), Value: func() string { return kit.Length(cx, get().Interval) }}
				}},
				x.recent(),
			}})
		}
		return kit.Scroll(append(sections, x.counts(cx), ui.FormSection{Title: locales.Settings(cx), Children: []core.Node{
			ui.FormRow{Title: locales.EmbeddingModel(cx), DetailFunc: func() string { return modelName(cx, get().Embedding) }},
			ui.FormRow{Title: locales.AnswerModel(cx), DetailFunc: func() string { return modelName(cx, get().Model) }},
			ui.FormRow{Title: locales.Created(cx), Value: func() string { return kit.Time(cx, get().Created) }},
		}})...)
	}}
}

func modelName(cx *core.Scope, name string) string {
	if name == "" {
		return locales.DefaultModel(cx)
	}
	return name
}

func (x *instancePage) lastSync(cx *core.Scope) string {
	list, ok := x.jobs.Get()
	switch {
	case !ok:
		return ""
	case len(list) == 0:
		return locales.Never(cx)
	case list[0].Active:
		return locales.UnderWay(cx)
	case list[0].Ended.IsZero():
		return kit.Ago(cx, list[0].Started)
	}
	return kit.Ago(cx, list[0].Ended)
}

// recentJobs is how many syncs the overview lists.
const recentJobs = 5

// recent are the latest syncs, with why each ended.
func (x *instancePage) recent() core.Node {
	return core.Dynamic(func(cx *core.Scope) core.Node {
		if x.jobs.State() == core.ResourceErrored {
			return kit.Trouble(cx, x.jobs.Err, x.jobs.Refetch)
		}
		list, _ := x.jobs.Get()
		var rows core.Group
		for _, j := range list[:min(len(list), recentJobs)] {
			title, about, took := j.ID, []string{locales.ByHand(cx)}, ""
			if !j.Started.IsZero() {
				title = kit.Time(cx, j.Started)
			}
			if j.Scheduled {
				about[0] = locales.BySchedule(cx)
			}
			switch j.Reason {
			case "":
			case "completed":
				about = append(about, locales.Completed(cx))
			default:
				about = append(about, j.Reason)
			}
			if j.Active {
				took = locales.UnderWay(cx)
			} else if d := j.Ended.Sub(j.Started).Round(time.Second); d > 0 && !j.Started.IsZero() {
				took = span(cx, d)
			}
			rows = append(rows, ui.FormRow{Title: title, Detail: strings.Join(about, " · "), Value: func() string { return took }, TestID: "job"})
		}
		return rows
	})
}

// span writes how long a sync took by its two largest units: "2 min 20 sec".
func span(cx *core.Scope, d time.Duration) string {
	short := func(n time.Duration, unit string) string {
		return i18n.FormatUnit(cx.Env().Language(), float64(n), unit, i18n.ShortWidth)
	}
	large, small, unit, rest := d/time.Minute, d%time.Minute/time.Second, "minute", "second"
	if d >= time.Hour {
		large, small, unit, rest = d/time.Hour, d%time.Hour/time.Minute, "hour", "minute"
	}
	switch {
	case large == 0:
		return short(small, rest)
	case small == 0:
		return short(large, unit)
	}
	return short(large, unit) + " " + short(small, rest)
}

// counts are the items by where they are, each a way to those items.
func (x *instancePage) counts(cx *core.Scope) core.Node {
	get := func() Stats { s, _ := x.stats.Get(); return s }
	known := func() bool { _, ok := x.stats.Get(); return ok && x.stats.Err() == nil && !get().Unknown }
	row := func(status Status, always bool, n func(Stats) int) core.Node {
		return core.Show{When: func() bool { return known() && (always || n(get()) > 0) }, Then: func(cx *core.Scope) core.Node {
			return kit.Row(ui.FormRow{Title: statusName(cx, status), TestID: "count-" + string(status), Value: func() string { return kit.Count(cx, float64(n(get()))) }, OnPress: func() {
				x.ask(func(q *ItemQuery) { *q = ItemQuery{Status: status} })
				x.tab.Set(tabItems)
			}})
		}}
	}
	return ui.FormSection{Title: locales.Items(cx), Children: []core.Node{
		row(Completed, true, func(s Stats) int { return s.Indexed }),
		row(Failed, true, func(s Stats) int { return s.Failed }),
		row(Running, false, func(s Stats) int { return s.Running }),
		row(Queued, false, func(s Stats) int { return s.Queued }),
		row(Outdated, false, func(s Stats) int { return s.Outdated }),
		row(Skipped, false, func(s Stats) int { return s.Skipped }),
		core.Show{When: func() bool { return !known() && x.stats.Err() == nil }, Then: func(cx *core.Scope) core.Node {
			return ui.FormRow{TitleStyle: core.Style{Color: core.ColorTextMuted}, TitleFunc: func() string {
				if get().Unknown {
					return locales.NotCounted(cx)
				}
				return "…"
			}}
		}},
		kit.Trouble(cx, x.stats.Err, x.stats.Refetch),
	}}
}

func (x *instancePage) remove() {
	p, r := x.page, x.ref
	p.confirm.AskTyped(r.ID, locales.DeleteTitle(p.cx, r.ID), locales.DeleteText(p.cx), locales.DeleteInstance(p.cx),
		func(ctx context.Context) error { return p.client.Delete(ctx, p.AccountID, r) },
		func() {
			kit.Notify(p.cx, locales.InstanceDeleted(p.cx))
			if g := p.playgrounds[r]; g != nil {
				g.stop()
				delete(p.playgrounds, r)
			}
			p.nav.Remove(func(o route) bool { return o.instance.Ref == r })
			p.instances.Refetch()
		})
}
