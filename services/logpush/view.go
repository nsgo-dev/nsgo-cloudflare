package logpush

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/logpush/locales"
	"github.com/nsgo-dev/nsgo-cloudflare/session"
)

// View lists the Logpush jobs of an account, or of one of its websites when ZoneID is set, turns them on and off, deletes and creates them. It fills what holds it.
type View struct {
	Session   *session.Session
	AccountID string
	// ZoneID and ZoneName are of the website, when the jobs are those of one.
	ZoneID, ZoneName string
	// Item opens the job with this ID, over the list. One that is not there says so and leaves the list.
	Item string
	// Back, when set, puts a back button before the list's title.
	Back func()
}

// Render implements core.Node.
func (v View) Render(cx *core.Scope) core.Node { return kit.Root(cx, v.build) }

// route is a page of the navigation stack: the list when its job has no ID.
type route struct{ job Job }

type page struct {
	View
	cx      *core.Scope
	client  *Client
	nav     *base.Nav[route]
	owner   Owner
	jobs    *core.Resource[[]Job]
	query   *core.Signal[string]
	task    *kit.Task
	confirm *kit.Confirm
	form    *form
}

func (v View) build(cx *core.Scope) core.Node {
	p := &page{View: v, cx: cx, client: NewClient(v.Session), nav: base.NewNav(cx, route{}), owner: Owner{AccountID: v.AccountID, ZoneID: v.ZoneID}, query: core.NewSignal(cx, ""), task: kit.NewTask(cx), confirm: kit.NewConfirm(cx)}
	p.jobs = kit.NewResource(cx, v.Session, v.AccountID+"/"+v.ZoneID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]Job, error) {
		return p.client.Jobs(ctx, p.owner)
	})
	p.form = newForm(p)
	kit.Follow(cx, kit.Arrive(cx, v.Item), p.nav, kit.Listed(p.jobs, func(j Job) route { return route{j} }), func(r route) kit.Item {
		if r.job.ID == 0 {
			return kit.Item{}
		}
		return kit.Item{ID: strconv.FormatInt(r.job.ID, 10), Name: r.job.Title()}
	})
	stack := p.nav.Stack(ui.FillRest, func(cx *core.Scope, r route, _ func() int) base.NavPage {
		if r.job.ID != 0 {
			return newDetail(p, cx, r.job).screen(cx)
		}
		if v.Back != nil {
			kit.LeaveKey.Provide(cx, &kit.Leave{When: func() bool { return true }, Go: v.Back})
		}
		return p.list(cx)
	})
	return core.View{Style: ui.FillRest, Children: []core.Node{stack, p.form, p.confirm}}
}

func (p *page) dashboard() string {
	if p.ZoneID != "" {
		return kit.DashZoneLogpush.In(p.AccountID, p.ZoneName)
	}
	return kit.DashLogpush.In(p.AccountID)
}

// stateText says how a job does, and in which color where that needs a look.
func stateText(cx *core.Scope, j Job) (string, ui.BadgeVariant) {
	switch {
	case !j.Enabled:
		return kit.OnOff(cx, false), ui.BadgeNeutral
	case j.Error != "" || !j.Failed.IsZero():
		return locales.Failing(cx), ui.BadgeDanger
	case j.Delivered.IsZero():
		return locales.Waiting(cx), ui.BadgeNeutral
	}
	return locales.Delivering(cx), ui.BadgeSuccess
}

func (p *page) list(cx *core.Scope) base.NavPage {
	add := kit.New(ui.Button{Text: locales.Add(cx), Icon: lucide.Plus, TestID: "add", OnPress: p.form.open})
	body := kit.Async[[]Job]{Resource: p.jobs, IsEmpty: func(l []Job) bool { return len(l) == 0 },
		Empty: kit.Blank{Icon: lucide.FileOutput, Title: locales.None(cx), TestID: "empty"},
		Then: func(cx *core.Scope, get func() []Job) core.Node {
			shown := func() []Job {
				q := p.query.Get()
				return slices.DeleteFunc(slices.Clone(get()), func(j Job) bool {
					return !kit.Matches(q, j.Name, j.Dataset.String(), string(j.Dataset), j.Destination)
				})
			}
			return core.VStack(ui.FillRest, kit.Bar(kit.Search(cx, p.query, locales.Filter(cx))),
				kit.Table[Job]{TestID: "job", Label: locales.Jobs(cx), Rows: shown, Key: func(j Job) string { return strconv.FormatInt(j.ID, 10) }, OnOpen: func(j Job) { p.nav.Push(route{j}) },
					Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
					Acts: func(j Job) []kit.Act {
						return []kit.Act{kit.Switching(cx, j.Enabled, func(on bool) { p.turn(j, on, p.jobs.Refetch, nil) })}
					},
					Columns: []kit.Column[Job]{
						{Title: locales.Name(cx), Flex: 2, Compare: kit.ByText(Job.Title), Text: Job.Title},
						{Title: locales.Dataset(cx), Flex: 2, Wide: true, Compare: kit.ByText(func(j Job) string { return j.Dataset.String() }), Text: func(j Job) string { return j.Dataset.String() }},
						{Title: locales.Destination(cx), Flex: 3, Text: func(j Job) string { return j.Destination }},
						{Title: locales.State(cx), Width: 104, Text: func(j Job) string { s, _ := stateText(cx, j); return s }, Cell: func(cx *core.Scope, row func() Job) core.Node {
							return core.Dynamic(func(cx *core.Scope) core.Node {
								text, color := stateText(cx, row())
								return ui.Badge{Text: text, Variant: color}
							})
						}},
						{Title: locales.Enabled(cx), Width: 52, Trailing: true, Text: func(j Job) string { return kit.OnOff(cx, j.Enabled) }, Cell: func(cx *core.Scope, row func() Job) core.Node {
							return ui.Switch{LabelFunc: func() string { return row().Title() }, Checked: func() bool { return row().Enabled }, Size: ui.SizeSmall, Disabled: p.task.Busy, TestID: "job-enabled", OnChange: func(on bool) { p.turn(core.Untracked(cx, row), on, p.jobs.Refetch, nil) }}
						}},
					}})
		}}
	title := "Logpush"
	if p.ZoneID != "" {
		title = locales.LogDelivery(cx)
	}
	return kit.Page{Title: title, TestID: "logpush", Body: body, Actions: []core.Node{kit.Refresh(cx, p.jobs.Loading, p.jobs.Refetch), kit.DashboardMenu(cx, p.dashboard()), add}}.Screen(cx)
}

// turn switches a job on, or off after a question, since what is logged until it is on again never arrives. done, when set, receives the job as it then is, and reload loads it again after a failure, which may be a lost answer.
func (p *page) turn(j Job, on bool, reload func(), done func(Job)) {
	var now Job
	work := func(ctx context.Context) (err error) {
		if now, err = p.client.Switch(ctx, p.owner, j.ID, on); err != nil {
			p.cx.Post(reload)
		}
		return err
	}
	settle := func() {
		list := core.Untracked(p.cx, func() []Job { l, _ := p.jobs.Get(); return slices.Clone(l) })
		if i := slices.IndexFunc(list, func(o Job) bool { return o.ID == j.ID }); i >= 0 {
			list[i] = now
			kit.Settle(p.cx, p.jobs, list)
		}
		if done != nil {
			done(now)
		}
	}
	if on {
		p.task.Run(work, settle)
		return
	}
	p.confirm.Ask(locales.OffTitle(p.cx, j.Title()), locales.OffText(p.cx), locales.TurnOff(p.cx), work, settle)
}

// detail is a job's page.
type detail struct {
	*page
	cx  *core.Scope
	id  int64
	job *core.Resource[Job]
}

func newDetail(p *page, cx *core.Scope, j Job) *detail {
	d := &detail{page: p, cx: cx, id: j.ID}
	d.job = core.NewResourceWithValue(cx, j, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (Job, error) {
		return p.client.Job(ctx, p.owner, d.id)
	})
	return d
}

func (d *detail) now() Job {
	j, _ := d.job.Get()
	return j
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	open := core.NewSignal(cx, false)
	menu := kit.More(open, locales.More(cx), kit.InDashboard(cx, d.dashboard()),
		ui.MenuItem{Text: locales.Delete(cx), Icon: lucide.Trash, Variant: ui.MenuItemDanger, TestID: "delete", OnSelect: func() {
			d.confirm.Ask(locales.DeleteTitle(d.cx, core.Untracked(cx, d.now).Title()), locales.DeleteText(d.cx), kit.DeleteLabel(d.cx), func(ctx context.Context) error { return d.client.Delete(ctx, d.owner, d.id) }, func() {
				kit.Notify(d.page.cx, locales.Deleted(d.page.cx))
				d.jobs.Refetch()
				d.nav.Remove(func(r route) bool { return r.job.ID == d.id })
			})
		}})
	return kit.Page{TitleFunc: func() string { return d.now().Title() }, Back: func() { d.nav.Pop(1) }, TestID: "job-page",
		Body:    kit.Async[Job]{Resource: d.job, Then: func(cx *core.Scope, get func() Job) core.Node { return d.sections(cx, get) }},
		Actions: []core.Node{kit.Refresh(cx, d.job.Loading, d.job.Refetch), menu}}.Screen(cx)
}

func (d *detail) sections(cx *core.Scope, get func() Job) core.Node {
	when := func(has func(j Job) bool, row core.Node) core.Node {
		return core.Show{When: func() bool { return has(get()) }, Then: func(*core.Scope) core.Node { return row }}
	}
	format := func() string {
		if get().Format == "csv" {
			return "CSV"
		}
		return "JSON"
	}
	return kit.Scroll(
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Enabled(cx), Control: ui.Switch{Label: locales.Enabled(cx), Checked: func() bool { return get().Enabled }, Disabled: d.task.Busy, TestID: "enabled", OnChange: func(on bool) {
				d.turn(core.Untracked(cx, get), on, func() { d.job.Refetch(); d.jobs.Refetch() }, func(now Job) { kit.Settle(d.cx, d.job, now) })
			}}},
			ui.FormRow{Title: locales.LastSuccess(cx), TestID: "delivered", Value: func() string {
				if get().Delivered.IsZero() {
					return locales.Never(cx)
				}
				return kit.Time(cx, get().Delivered)
			}},
			when(func(j Job) bool { return !j.Failed.IsZero() }, ui.FormRow{Title: locales.LastFailure(cx), Value: func() string { return kit.Time(cx, get().Failed) }}),
			when(func(j Job) bool { return j.Error != "" }, ui.FormRow{Title: locales.Reason(cx), DetailFunc: func() string { return get().Error }, DetailStyle: core.Style{Color: core.ColorDanger}, TestID: "error"}),
		}},
		ui.FormSection{Children: []core.Node{
			ui.FormRow{Title: locales.Dataset(cx), Value: func() string { return get().Dataset.String() }},
			ui.FormRow{Title: locales.Destination(cx), Below: core.Text{ContentFunc: func() string { return cmp.Or(get().Destination, "–") }, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted}), TestID: "destination"}},
			ui.FormRow{Title: locales.Format(cx), Value: format},
			when(func(j Job) bool { return j.Sample < 1 }, ui.FormRow{Title: locales.Sample(cx), Value: func() string { return strconv.FormatFloat(get().Sample*100, 'g', 4, 64) + "%" }}),
			when(func(j Job) bool { return len(j.Fields) > 0 }, ui.FormRow{Title: locales.Fields(cx), DetailFunc: func() string { return strings.Join(get().Fields, ", ") }}),
			ui.FormRow{Title: locales.Id(cx), Value: func() string { return strconv.FormatInt(get().ID, 10) }},
		}})
}
