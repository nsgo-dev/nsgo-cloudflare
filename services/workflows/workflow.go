package workflows

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/workflows/locales"
)

// tab is a part of a workflow's page.
type tab uint8

const (
	tabInstances tab = iota
	tabMetrics
	tabVersions
	tabDetails
)

// chunk is the pages of a workflow's instances so far.
type chunk struct {
	filter Filter
	items  []Instance
	pages  int
	// next asks for the page after them, empty after the last.
	next string
}

// workflowPage is the state of a workflow's page, which the pages of its instances share.
type workflowPage struct {
	*page
	cx      *core.Scope
	name    string
	tab     *core.Signal[tab]
	confirm *kit.Confirm

	workflow  *core.Resource[Workflow]
	versions  *core.Resource[[]Version]
	account   *core.Resource[Retention]
	status    *core.Signal[Status]
	dates     *core.Signal[base.DateValue]
	query     *core.Signal[string]
	instances *core.Resource[chunk]
	next      *kit.Task
	poll      *poll
	metrics   *metrics

	starting   *core.Signal[bool]
	id, params *core.Signal[string]
	version    *core.Signal[Version]
	showing    *core.Signal[bool]
	keeping    retentionForm

	// selected are the IDs of the instances picked for the batch, which batchTask does while batching shows it.
	selected  *core.Signal[map[string]bool]
	batch     *core.Signal[batch]
	batching  *core.Signal[bool]
	batchTask *kit.Task
}

func (p *page) workflow(cx *core.Scope, name string, top func() bool) base.NavPage {
	w := &workflowPage{page: p, cx: cx, name: name, tab: core.NewSignal(cx, tabInstances), confirm: kit.NewConfirm(cx), status: core.NewSignal(cx, Status("")), query: core.NewSignal(cx, ""), next: kit.NewTask(cx),
		starting: core.NewSignal(cx, false), id: core.NewSignal(cx, ""), params: core.NewSignal(cx, ""), version: core.NewSignal(cx, Version{}), showing: core.NewSignal(cx, false),
		dates: core.NewSignal(cx, base.DateValue{}), keeping: newRetentionForm(cx), selected: core.NewSignalFunc(cx, map[string]bool{}, nil), batch: core.NewSignalFunc(cx, batch{}, nil), batching: core.NewSignal(cx, false), batchTask: kit.NewTask(cx)}
	w.workflow = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Workflow, error) {
		return p.client.Get(ctx, p.AccountID, name)
	})
	w.versions = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Version, error) {
		return p.client.Versions(ctx, p.AccountID, name)
	})
	w.account = core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Retention, error) {
		return p.client.Retention(ctx, p.AccountID)
	})
	w.instances = kit.NewResource(cx, p.Session, p.AccountID+"/"+w.name, func() (Filter, bool) { return w.filter(), true }, func(ctx context.Context, f Filter, _ core.ResourceInfo) (chunk, error) {
		return w.fetch(ctx, f, 1)
	})
	core.Watch(cx, w.filter, func(Filter) { w.unpick() })
	kit.Steady(cx, func() bool { return len(w.selected.Get()) > 0 })
	w.poll = newPoll(cx, func() time.Duration {
		if !top() || w.tab.Get() != tabInstances || w.next.Busy() {
			return 0
		}
		return w.pace()
	}, w.instances.Loading, func() { w.workflow.Refetch(); w.instances.Refetch() }, func() { w.instances.Get() }, w.ask)
	cx.Effect(func() {
		// Why a page did not load is of no use to a list that starts over.
		if w.instances.Loading() {
			w.next.Reset()
		}
	})

	measured := core.NewSignal(cx, false)
	cx.Effect(func() {
		if w.tab.Get() == tabMetrics {
			measured.Set(true)
		}
	})
	w.metrics = newMetrics(cx, w, measured.Get)

	refetch := func() {
		w.workflow.Refetch()
		switch w.tab.GetUntracked() {
		case tabInstances:
			w.instances.Refetch()
			return
		case tabMetrics:
			w.metrics.runs.Refetch()
			return
		}
		w.versions.Refetch()
		w.account.Refetch()
	}
	loading := func() bool {
		switch w.tab.Get() {
		case tabInstances:
			return w.instances.Loading()
		case tabMetrics:
			return w.metrics.runs.Loading()
		}
		return w.versions.Loading() || w.workflow.Loading()
	}
	orphan := func() bool { now, _ := w.workflow.Get(); return now.ScriptDeleted }
	return kit.Page{Title: name, Back: p.back, TestID: "workflow-page",
		Actions: []core.Node{
			kit.Refresh(cx, loading, refetch),
			kit.More(core.NewSignal(cx, false), locales.More(cx), kit.InDashboard(cx, kit.DashWorkflow.In(p.AccountID, name)), ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete-workflow", OnSelect: w.remove}),
			ui.Button{Text: locales.StartAction(cx), Label: locales.Start(cx), Icon: lucide.Play, Disabled: orphan, TestID: "start", OnPress: func() {
				w.id.Set("")
				w.starting.Set(true)
			}},
		},
		Body: core.Group{
			tabs(name, w.tab, ui.Option[tab]{Value: tabInstances, Label: locales.Instances(cx), TestID: "tab-instances"},
				ui.Option[tab]{Value: tabMetrics, Label: locales.Metrics(cx), TestID: "tab-metrics"},
				ui.Option[tab]{Value: tabVersions, Label: locales.Versions(cx), TestID: "tab-versions"},
				ui.Option[tab]{Value: tabDetails, Label: locales.Details(cx), TestID: "tab-details"}),
			core.Dynamic(func(cx *core.Scope) core.Node {
				switch w.tab.Get() {
				case tabMetrics:
					return kit.Scroll(w.metrics)
				case tabVersions:
					return w.versionList(cx)
				case tabDetails:
					return w.details(cx)
				}
				return w.instanceList(cx)
			}),
			w.startForm(cx), w.retentionDialog(cx), core.Dynamic(w.versionDialog), w.batchDialog(cx), w.confirm,
		}}.Screen(cx)
}

// tabs are the parts of a page, over them.
func tabs[T comparable](label string, value *core.Signal[T], options ...ui.Option[T]) core.Node {
	return core.View{Style: core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(0, 2), Borders: core.Edges{Bottom: 1}, BorderColor: ui.ColorLine}, Children: []core.Node{
		ui.Tabs[T]{Variant: ui.TabsUnderline, Label: label, TestID: "tabs", Value: value.Get, OnChange: value.Set, Options: options},
	}}
}

// fetch loads as many pages of the instances as there are to show.
func (w *workflowPage) fetch(ctx context.Context, f Filter, pages int) (chunk, error) {
	c := chunk{filter: f}
	for c.pages < pages && (c.pages == 0 || c.next != "") {
		items, next, err := w.client.Find(ctx, w.AccountID, w.name, f, c.next)
		if err != nil {
			return chunk{}, err
		}
		c = c.with(items, next)
	}
	return c, nil
}

// with is c with another page, without what is in both, as after new instances moved the pages.
func (c chunk) with(items []Instance, next string) chunk {
	all := slices.Clone(c.items)
	for _, item := range items {
		if !slices.ContainsFunc(c.items, func(old Instance) bool { return old.ID == item.ID }) {
			all = append(all, item)
		}
	}
	return chunk{filter: c.filter, items: all, pages: c.pages + 1, next: next}
}

// filter is what the user chose to see: a status, and days by the user's own clock.
func (w *workflowPage) filter() Filter {
	f := Filter{Status: w.status.Get()}
	if days := w.dates.Get(); days.Complete() {
		f.From, f.To = localDay(days.Start), localDay(days.End).AddDate(0, 0, 1)
	}
	return f
}

// localDay is the start of the user's day that d, a day in UTC as date values are, stands for.
func localDay(d time.Time) time.Time {
	return time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.Local)
}

// loaded are the instances of the chosen filter, unless they are still those of the one before.
func (w *workflowPage) loaded() (chunk, bool) {
	c, ok := w.instances.Get()
	return c, ok && c.filter == w.filter()
}

// pace is how often to look whether the instances changed: seldom when they only wait, and less often the more pages that takes.
func (w *workflowPage) pace() time.Duration {
	c, _ := w.loaded()
	pace := time.Duration(0)
	for _, one := range c.items {
		if one.Status.moving() {
			return time.Duration(max(c.pages, 1)) * 5 * time.Second
		}
		if one.Status == Waiting {
			pace = longestWait
		}
	}
	return pace
}

func (w *workflowPage) ask() (func(context.Context) error, func()) {
	filter := core.Untracked(w.cx, w.filter)
	c := core.Untracked(w.cx, func() chunk { c, _ := w.loaded(); return c })
	var fresh chunk
	var now Workflow
	var counted error
	return func(ctx context.Context) (err error) {
			if fresh, err = w.fetch(ctx, filter, max(c.pages, 1)); err == nil {
				now, counted = w.client.Get(ctx, w.AccountID, w.name)
			}
			return err
		}, func() {
			w.instances.Mutate(fresh)
			if counted == nil {
				w.workflow.Mutate(now)
			}
		}
}

// scrolled loads the next page as the end of the list comes near, which that of a search is not.
func (w *workflowPage) scrolled() {
	if w.query.GetUntracked() == "" {
		w.more()
	}
}

// more loads the next page, if there is one.
func (w *workflowPage) more() {
	c := core.Untracked(w.cx, func() chunk { c, _ := w.loaded(); return c })
	if c.next == "" || w.instances.Err() != nil {
		return
	}
	// A poll that is out would not have the page this one adds.
	w.poll.task.Stop()
	shown := w.poll.shown
	var items []Instance
	var next string
	w.next.RunQuiet(func(ctx context.Context) (err error) {
		items, next, err = w.client.Find(ctx, w.AccountID, w.name, c.filter, c.next)
		return err
	}, func() {
		// A refresh or another status meanwhile started the list over.
		if w.poll.shown == shown {
			w.instances.Mutate(c.with(items, next))
		}
	})
}

func (w *workflowPage) open(id string) { w.nav.Push(route{of: w, instance: id}) }

func (w *workflowPage) instanceList(cx *core.Scope) core.Node {
	filter := ui.Select[Status]{Label: locales.Status(cx), Value: w.status.Get, OnChange: w.status.Set, TestID: "status", Style: core.Style{Width: core.Pt(170), FlexShrink: core.NoShrink},
		OptionsFunc: func() []ui.Option[Status] {
			options := []ui.Option[Status]{{Label: locales.AllStatuses(cx), TestID: "status-all"}}
			now, _ := w.workflow.Get()
			for _, s := range Statuses() {
				label := statusName(cx, s)
				if n := now.Instances[s]; n > 0 {
					label = locales.Count(cx, label, n)
				}
				options = append(options, ui.Option[Status]{Value: s, Label: label, TestID: "status-" + string(s)})
			}
			return options
		}}
	stale := core.NewMemo(cx, func() bool {
		_, ok := w.loaded()
		return !ok && w.instances.Err() == nil
	})
	return core.VStack(ui.FillRest,
		core.Show{When: func() bool { return len(w.picked()) > 0 }, Then: w.selection, Else: func(cx *core.Scope) core.Node {
			// The dates take a line of their own on a phone.
			return core.HStack(core.Style{Gap: 8, RowGap: 8, Wrap: core.Wrap, FlexShrink: core.NoShrink, Padding: core.Edges{Top: 10, Right: kit.Gutter, Bottom: 8, Left: kit.Gutter}},
				core.HStack(core.Style{FlexGrow: 1, FlexBasis: core.Pt(140), MinWidth: core.Pt(0), MaxWidth: core.Pt(320)}, kit.Search(cx, w.query, locales.FindInstance(cx))),
				filter,
				ui.DatePicker{Range: true, Cleanable: true, Label: locales.CreatedOn(cx), Placeholder: locales.CreatedOn(cx), Value: w.dates.Get, OnChange: w.dates.Set, TestID: "dates", Style: core.Style{FlexGrow: 1, FlexBasis: core.Pt(220), MinWidth: core.Pt(0), MaxWidth: core.Pt(300)},
					DisabledMatcher: func(day time.Time) bool { return localDay(day).After(time.Now()) }})
		}},
		core.Show{When: stale.Get,
			Then: func(cx *core.Scope) core.Node {
				return core.VStack(core.Style{Padding: core.All(kit.Gutter), FlexGrow: 1}, ui.Skeleton{Lines: 5, Label: locales.Loading(cx), TestID: "loading"})
			},
			Else: func(cx *core.Scope) core.Node {
				return kit.Async[chunk]{Resource: w.instances, Then: func(cx *core.Scope, get func() chunk) core.Node {
					width := core.NewSignal(cx, core.Points(0))
					narrow := core.NewMemo(cx, func() bool { return width.Get() < kit.CompactWidth })
					return core.View{Style: ui.FillRest, OnLayout: func(b core.Bounds) { width.Set(b.Size.Width) }, Children: []core.Node{
						core.Dynamic(func(cx *core.Scope) core.Node { return w.instanceTable(cx, get, narrow.Get()) })}}
				}}
			}})
}

// shown are the loaded instances that the search finds.
func (w *workflowPage) shown() []Instance {
	c, _ := w.instances.Get()
	return kit.Filter(c.items, w.query.Get(), func(m kit.Matcher, one Instance) bool { return m.Match(one.ID, one.Event) })
}

// instanceTable is the loaded instances. Their checkboxes lead in a wide table, and end the row where its columns stack.
func (w *workflowPage) instanceTable(cx *core.Scope, get func() chunk, narrow bool) core.Node {
	check := kit.Column[Instance]{Width: 16, Trailing: true, Cell: func(cx *core.Scope, row func() Instance) core.Node {
		return ui.Checkbox{LabelFunc: func() string { return locales.SelectNamed(cx, row().ID) }, Checked: func() bool { return w.selected.Get()[row().ID] }, TestID: "select",
			OnChange: func(on bool) { w.pick(on, core.Untracked(cx, row).ID) }}
	}}
	columns := []kit.Column[Instance]{
		{Title: locales.Id(cx), Flex: 2, Text: func(one Instance) string { return one.ID }},
		{Title: locales.StartedBy(cx), Wide: true, Text: func(one Instance) string { return sourceName(cx, one.Source, one.Event) }},
		{Title: locales.Created(cx), Width: 96, Text: func(one Instance) string { return kit.Ago(cx, one.Created) }},
		{Title: locales.Duration(cx), Width: 96, Text: func(one Instance) string {
			if one.Ended.IsZero() {
				return ""
			}
			return between(cx, one.Started, one.Ended)
		}},
		{Title: locales.Status(cx), Width: 100, Trailing: true, Text: func(one Instance) string { return statusName(cx, one.Status) }, Cell: func(cx *core.Scope, row func() Instance) core.Node {
			return statusBadge(cx, "", func() Status { return row().Status })
		}},
	}
	if narrow {
		columns = append(columns, check)
	} else {
		// The table mutes every column after the first, which the checkboxes are here.
		columns[0].Cell = func(_ *core.Scope, row func() Instance) core.Node {
			return core.Text{ContentFunc: func() string { return row().ID }, MaxLines: 1, Style: ui.TypeLabel}
		}
		columns = append([]kit.Column[Instance]{check}, columns...)
	}
	return core.VStack(ui.FillRest,
		kit.Trouble(cx, w.poll.failed.Get, w.instances.Refetch),
		kit.Table[Instance]{TestID: "instance", Label: locales.Instances(cx), Rows: w.shown, Key: func(one Instance) string { return one.ID }, Name: func(one Instance) string { return one.ID },
			Acts: func(one Instance) []kit.Act {
				return []kit.Act{kit.Picking(cx, w.selected.Get()[one.ID], func(on bool) { w.pick(on, one.ID) })}
			},
			OnOpen: func(one Instance) { w.open(one.ID) }, OnLoadMore: w.scrolled,
			Empty:   core.Dynamic(func(cx *core.Scope) core.Node { return w.noInstances(cx, len(get().items)) }),
			Columns: columns},
		core.Show{When: func() bool { return w.elsewhere(get()) }, Then: func(cx *core.Scope) core.Node {
			return core.HStack(core.Style{FlexShrink: core.NoShrink, Padding: core.Symmetric(8, kit.Gutter)}, w.openTyped(cx))
		}},
		kit.Trouble(cx, w.next.Err, w.more),
		foot(func() string {
			kept, known := w.kept()
			switch {
			case !known:
				return ""
			case kept == Retention{}:
				return locales.KeptByPlan(cx)
			case kept.Success == kept.Error:
				return locales.KeptSame(cx, kit.Length(cx, kept.Success))
			}
			return locales.Kept(cx, orElse(cx, kept.Success, locales.ThePlans(cx)), orElse(cx, kept.Error, locales.ThePlans(cx)))
		}, core.Show{When: w.next.Busy, Then: func(cx *core.Scope) core.Node { return ui.Spinner{Label: locales.Loading(cx)} }}))
}

// noInstances shows where the table has no rows: loaded is how many there are but for the search.
func (w *workflowPage) noInstances(cx *core.Scope, loaded int) core.Node {
	if w.typed() == "" {
		return kit.Blank{Icon: lucide.Workflow, Title: locales.NoInstances(cx), TestID: "no-instances"}
	}
	return kit.Blank{Icon: lucide.SearchX, Title: locales.NoneFound(cx, loaded), Action: w.openTyped(cx), TestID: "none-found"}
}

// typed is what the search holds, which may be the ID of an instance that is not loaded.
func (w *workflowPage) typed() string { return strings.TrimSpace(w.query.Get()) }

// elsewhere reports whether what the search holds is in the list only as a part of other IDs, while there are instances the list does not have.
func (w *workflowPage) elsewhere(c chunk) bool {
	id := w.typed()
	return id != "" && (c.next != "" || c.filter != Filter{}) && !slices.ContainsFunc(c.items, func(one Instance) bool { return one.ID == id }) &&
		slices.ContainsFunc(c.items, func(one Instance) bool { return kit.Matches(id, one.ID, one.Event) })
}

// openTyped opens the instance with the ID that was typed, nil for what is too long to be one.
func (w *workflowPage) openTyped(cx *core.Scope) core.Node {
	// The IDs of a schedule's instances have other characters too, and are longer.
	if len(w.typed()) > 271 {
		return nil
	}
	return ui.Button{TextFunc: func() string { return locales.OpenId(cx, oneLine(w.typed())) }, Variant: ui.ButtonSecondary, OnPress: func() { w.open(core.Untracked(cx, w.typed)) }, TestID: "open-id"}
}

// kept is how long the workflow's instances are kept, by its newest version or else the account, once both are known.
func (w *workflowPage) kept() (Retention, bool) {
	_, ok := w.versions.Get()
	own := w.own()
	account, set := w.account.Get()
	return own.Or(account), ok && (set || own.Success > 0 && own.Error > 0)
}

func (w *workflowPage) remove() {
	cx := w.page.cx
	w.confirm.AskTyped(w.name, locales.DeleteTitle(cx), locales.DeleteText(cx, w.name), locales.Delete(cx),
		func(ctx context.Context) error { return w.client.Delete(ctx, w.AccountID, w.name) },
		func() {
			kit.Notify(cx, locales.Deleted(cx))
			w.nav.PopToRoot()
			w.list.Refetch()
		})
}

func (w *workflowPage) startForm(cx *core.Scope) core.Node {
	var made Instance
	taken := errors.New(locales.IdTaken(cx))
	return kit.Form{Open: w.starting, Title: locales.Start(cx), Action: locales.StartAction(cx), TestID: "start-form",
		Reload: w.instances.Refetch,
		Fields: []core.Node{
			nameField(locales.InstanceId(cx), "start-id", locales.Automatic(cx), locales.BadId(cx), w.id),
			jsonField(cx, locales.Params(cx), "start-params", w.params),
		},
		Valid: func() bool { return (w.id.Get() == "" || ValidID(w.id.Get())) && jsonProblem(cx, w.params.Get()) == "" },
		Submit: func() func(ctx context.Context) error {
			id, params := w.id.GetUntracked(), w.params.GetUntracked()
			return func(ctx context.Context) (err error) {
				if made, err = w.client.Start(ctx, w.AccountID, w.name, id, params); IsTaken(err) {
					return taken
				}
				return err
			}
		},
		Done: func() {
			kit.Notify(w.page.cx, locales.Started(w.page.cx))
			w.instances.Refetch()
			w.workflow.Refetch()
			w.list.Refetch()
			w.open(made.ID)
		}}
}

func languageName(cx *core.Scope, v Version) string {
	switch v.Language {
	case "javascript":
		return locales.Javascript(cx)
	case "python":
		return locales.Python(cx)
	}
	return v.Language
}

// short is the start of a UUID, enough to tell versions apart.
func short(id string) string {
	head, _, _ := strings.Cut(id, "-")
	return head
}

func (w *workflowPage) versionList(cx *core.Scope) core.Node {
	return kit.Async[[]Version]{Resource: w.versions, IsEmpty: func(l []Version) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.Layers, Title: locales.NoVersions(cx), TestID: "no-versions"},
		Then: func(cx *core.Scope, get func() []Version) core.Node {
			current := func(v Version) string {
				if l := get(); len(l) > 0 && l[0].ID == v.ID {
					return locales.Current(cx)
				}
				return ""
			}
			return kit.Table[Version]{TestID: "version", Label: locales.Versions(cx), Rows: get, Key: func(v Version) string { return v.ID },
				OnOpen: func(v Version) {
					w.version.Set(v)
					w.showing.Set(true)
				},
				Columns: []kit.Column[Version]{
					{Title: locales.Version(cx), Mono: true, Text: func(v Version) string { return short(v.ID) }},
					{Title: locales.Class(cx), Text: func(v Version) string { return v.Class }},
					{Title: locales.Language(cx), Wide: true, Text: func(v Version) string { return languageName(cx, v) }},
					{Title: locales.Created(cx), Width: 120, Text: func(v Version) string { return kit.Ago(cx, v.Created) }},
					{Width: 80, Trailing: true, Text: current, Cell: func(cx *core.Scope, row func() Version) core.Node {
						return core.Show{When: func() bool { return current(row()) != "" }, Then: func(cx *core.Scope) core.Node {
							return ui.Badge{Text: locales.Current(cx), Variant: ui.BadgeSuccess}
						}}
					}},
				}}
		}}
}

// orElse is d's length, or other for the default.
func orElse(cx *core.Scope, d time.Duration, other string) string {
	if d == 0 {
		return other
	}
	return kit.Length(cx, d)
}

func (w *workflowPage) versionDialog(cx *core.Scope) core.Node {
	v := w.version.Get()
	if v.ID == "" {
		return nil
	}
	account, set := w.account.Get()
	other := locales.PlanDefault(cx)
	if !set {
		other = locales.NoNext(cx)
	}
	steps := ui.FormRow{Title: locales.Steps(cx), TestID: "open-plan", OnPress: func() {
		w.showing.Set(false)
		w.nav.Push(route{of: w, version: v})
	}}
	return kit.Info{Open: w.showing, Title: locales.Version(cx), TestID: "version-info", Children: []core.Node{
		ui.FormSection{Children: []core.Node{
			kit.Value(cx, locales.Id(cx), func() string { return v.ID }),
			row(locales.Class(cx), v.Class),
			row(locales.Language(cx), languageName(cx, v)),
			row(locales.Created(cx), kit.Time(cx, v.Created)),
			steps,
		}},
		ui.FormSection{Title: locales.Retention(cx), Children: retentionRows(cx, v.Retention.Or(account), other, nil)},
		ui.FormSection{Title: locales.Limits(cx), Children: limitRows(cx, v)},
	}}
}

// retentionRows says how long instances are kept, and other for what is left to the default. edit, unless nil, is for changing it.
func retentionRows(cx *core.Scope, kept Retention, other string, edit func()) []core.Node {
	line := func(id, title string, d time.Duration) core.Node {
		r := ui.FormRow{Title: title, Value: func() string { return orElse(cx, d, other) }, OnPress: edit, TestID: id}
		if edit == nil {
			return r
		}
		return kit.Row(r)
	}
	return []core.Node{line("kept-success", locales.CompleteOrTerminated(cx), kept.Success), line("kept-error", locales.Errored(cx), kept.Error)}
}

func limitRows(cx *core.Scope, v Version) []core.Node {
	number := func(n int, other string) string {
		if n == 0 {
			return other
		}
		return kit.Count(cx, float64(n))
	}
	return []core.Node{
		row(locales.Concurrency(cx), number(v.Concurrency, locales.AccountLimit(cx))),
		row(locales.MaxSteps(cx), number(v.Steps, locales.StepsByPlan(cx))),
		row(locales.MaxOutput(cx), kit.Bytes(cx, MaxStepOutput)),
	}
}

func (w *workflowPage) details(cx *core.Scope) core.Node {
	failure := func() error { return cmp.Or(w.versions.Err(), w.account.Err()) }
	return kit.Async[Workflow]{Resource: w.workflow, Then: func(cx *core.Scope, get func() Workflow) core.Node {
		return kit.Scroll(
			core.Dynamic(func(cx *core.Scope) core.Node {
				now := get()
				worker := row(locales.Worker(cx), now.Script)
				if now.ScriptDeleted {
					worker = ui.FormRow{Title: locales.Worker(cx), Value: func() string { return now.Script }, Control: ui.Badge{Text: locales.WorkerDeleted(cx), Variant: ui.BadgeWarn}}
				}
				rows := []core.Node{worker, row(locales.Class(cx), now.Class)}
				if now.Jurisdiction != "" {
					rows = append(rows, row(locales.Jurisdiction(cx), strings.ToUpper(now.Jurisdiction)))
				}
				last := kit.Time(cx, now.Triggered)
				if last == "" {
					last = locales.Never(cx)
				}
				return ui.FormSection{TestID: "about", Children: append(rows, row(locales.Created(cx), kit.Time(cx, now.Created)), row(locales.LastRun(cx), last), kit.Value(cx, locales.Id(cx), func() string { return now.ID }))}
			}),
			core.Dynamic(func(cx *core.Scope) core.Node {
				var rows []core.Node
				for _, s := range get().Schedules {
					next := locales.NoNext(cx)
					if !s.Next.IsZero() {
						next = locales.Next(cx, kit.Time(cx, s.Next))
					}
					rows = append(rows, ui.FormRow{Title: s.Cron, TitleStyle: core.Style{FontFamily: ui.Mono, FontSize: 12}, Detail: next, TestID: "schedule"})
				}
				if len(rows) == 0 {
					return nil
				}
				return ui.FormSection{Title: locales.Schedules(cx), Children: rows}
			}),
			core.Show{When: func() bool { return failure() != nil },
				Then: func(cx *core.Scope) core.Node {
					return kit.Trouble(cx, failure, func() { w.versions.Refetch(); w.account.Refetch() })
				},
				Else: func(cx *core.Scope) core.Node {
					return core.Dynamic(func(cx *core.Scope) core.Node {
						kept, known := w.kept()
						if !known {
							return ui.Skeleton{Lines: 4, Label: locales.Loading(cx)}
						}
						versions, _ := w.versions.Get()
						var v Version
						if len(versions) > 0 {
							v = versions[0]
						}
						edit := w.editRetention
						if get().ScriptDeleted || len(versions) == 0 {
							// A version is of a Worker's code.
							edit = nil
						}
						return core.VStack(core.Style{Gap: 20},
							ui.FormSection{Title: locales.Retention(cx), Footer: locales.RetentionNote(cx), Children: retentionRows(cx, kept, locales.PlanDefault(cx), edit), TestID: "retention"},
							ui.FormSection{Title: locales.Limits(cx), Children: limitRows(cx, v), TestID: "limits"})
					})
				}})
	}}
}
