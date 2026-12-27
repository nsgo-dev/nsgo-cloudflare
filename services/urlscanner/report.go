package urlscanner

import (
	"context"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/nsgo-dev/nsgo/base"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/icons/lucide"
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nsgo-dev/nsgo-cloudflare/internal/kit"
	"github.com/nsgo-dev/nsgo-cloudflare/services/urlscanner/locales"
)

// looksEvery is how long a page waits before it asks again for a scan that goes on: Cloudflare recommends 10 to 30 seconds.
const looksEvery = 10 * time.Second

// finding is a report, once it is there.
type finding struct {
	Report
	done bool
}

// detail is a scan's page.
type detail struct {
	*page
	cx     *core.Scope
	scan   Scan
	report *core.Resource[finding]
}

func newDetail(p *page, cx *core.Scope, s Scan) *detail {
	d := &detail{page: p, cx: cx, scan: s}
	get := func(ctx context.Context) (finding, error) {
		r, err := p.client.Report(ctx, p.AccountID, s.ID)
		if err == ErrUnfinished {
			return finding{}, nil
		}
		return finding{r, err == nil}, err
	}
	d.report = kit.NewResource(cx, p.Session, p.AccountID+"/"+s.ID, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) (finding, error) { return get(ctx) })
	done := core.NewMemo(cx, func() bool { f, _ := d.report.Get(); return f.done })
	// waited is whether the scan went on when it was looked at.
	waited := false
	cx.Effect(func() {
		if f, known := d.report.Get(); known && !f.done {
			waited = true
		}
	})
	core.Watch(cx, done.Get, func(done bool) {
		if done && waited {
			f, _ := d.report.Get()
			why := ""
			if f.Failed {
				why = locales.DidNotOpen(cx)
			} else if f.Malicious {
				why = locales.Malicious(cx)
			}
			kit.TellWork(cx, kit.Scanning, s.ID, host(s.Address), why, f.Failed)
		}
		// The list has a scan once it is finished.
		list := core.Untracked(cx, func() []Scan { l, _ := p.scans.Get(); return l })
		if done && !slices.ContainsFunc(list, func(o Scan) bool { return o.ID == s.ID }) {
			p.scans.Refetch()
		}
	})
	// It gives up when a look fails, until the page is refreshed.
	task := kit.NewTask(cx)
	cx.Effect(func() {
		if d.report.Loading() {
			task.Reset()
		}
	})
	cx.Effect(func() {
		now, ok := d.report.Get()
		if !ok || now.done || d.report.Loading() || d.report.Err() != nil || task.Busy() || task.Err() != nil || cx.Env().Lifecycle() == core.LifecycleBackground {
			return
		}
		stop := cx.AfterFunc(looksEvery, func() {
			var next finding
			task.RunQuiet(func(ctx context.Context) (err error) {
				next, err = get(ctx)
				return err
			}, func() { kit.Settle(cx, d.report, next) })
		})
		cx.Cleanup(func() { stop() })
	})
	return d
}

func (d *detail) screen(cx *core.Scope) base.NavPage {
	done := func() bool { f, _ := d.report.Get(); return f.done }
	return kit.Page{Title: host(d.scan.Address), Back: func() { d.nav.Pop(1) }, TestID: "report-page",
		Body: kit.Async[finding]{Resource: d.report, Then: func(cx *core.Scope, get func() finding) core.Node {
			// What was there from before gives way to the report that loads after it, and one that says the same leaves the page as it stands.
			report := core.NewMemoFunc(cx, get, func(a, b finding) bool { return reflect.DeepEqual(a, b) })
			return core.Dynamic(func(cx *core.Scope) core.Node {
				if f := report.Get(); f.done {
					return d.sections(cx, f.Report)
				}
				return core.View{Style: core.Style{FlexGrow: 1, AlignItems: core.AlignCenter, JustifyContent: core.JustifyCenter, Gap: 12, Padding: core.All(kit.Gutter)}, TestID: "scanning", Children: []core.Node{
					ui.Progress{Label: locales.Scanning(cx), Value: func() float32 { return 0 }, Indeterminate: func() bool { return true }, Style: core.Style{Width: core.Pt(200)}},
					core.Text{Content: locales.Scanning(cx), Style: ui.TypeTitle.Merge(core.Style{Color: core.ColorTextMuted})},
					core.Text{Content: d.scan.Address, MaxLines: 2, Style: ui.TypeCaption.Merge(core.Style{Color: core.ColorTextMuted, TextAlign: core.TextAlignCenter})},
				}}
			})
		}},
		Actions: []core.Node{
			kit.Refresh(cx, d.report.Loading, d.report.Refetch),
			kit.MoreWhile(locales.More(cx),
				kit.Choice{When: func() bool { return true }, Item: ui.MenuItem{Text: locales.CopyId(cx), Icon: lucide.Copy, TestID: "copy-id", OnSelect: func() {
					cx.SetClipboard(d.scan.ID)
					kit.Notify(cx, locales.Copied(cx))
				}}},
				kit.Choice{When: func() bool { f, _ := d.report.Get(); return f.Page != "" }, Item: ui.MenuItem{Text: locales.OpenReport(cx), Icon: lucide.ExternalLink, TestID: "open-report", OnSelect: func() {
					cx.OpenURL(core.Untracked(cx, func() string { f, _ := d.report.Get(); return f.Page }), nil)
				}}},
				kit.Choice{When: func() bool { return true }, Item: kit.InDashboard(cx, kit.DashInvestigate.In(d.AccountID))}),
			core.Show{When: done, Then: func(cx *core.Scope) core.Node {
				return kit.New(ui.Button{Text: locales.Again(cx), Variant: ui.ButtonSecondary, TestID: "again", OnPress: func() { d.show(d.scan.Address) }})
			}},
		}}.Screen(cx)
}

func (d *detail) sections(cx *core.Scope, r Report) core.Node {
	row := func(title, value string) core.Node {
		if value == "" {
			return nil
		}
		return ui.FormRow{Title: title, Value: func() string { return value }}
	}
	long := func(title, value, id string) core.Node {
		return ui.FormRow{Title: title, TestID: id, Below: core.Text{Content: value, Selectable: core.SelectableOn, Style: ui.TypeCode.Merge(core.Style{Color: core.ColorTextMuted})}, Control: kit.CopyButton(cx, title, func() string { return value })}
	}
	verdict := ui.FormRow{Title: locales.Verdict(cx), Control: badge(func() (string, ui.BadgeVariant) { return verdictText(cx, r.Malicious) }), Detail: strings.Join(r.Threats, ", ")}
	if !r.Judged && !r.Malicious {
		verdict.Control = ui.Badge{Text: locales.NoVerdict(cx), TestID: "verdict"}
	}
	first := []core.Node{verdict}
	if r.Failed {
		first = append(first, ui.FormRow{Title: locales.DidNotOpen(cx), TitleStyle: core.Style{Color: core.ColorDanger}, TestID: "failed"})
	}
	first = append(first, long(locales.Address(cx), r.Address, "submitted"))
	if r.Final != "" && r.Final != r.Address {
		first = append(first, long(locales.LedTo(cx), r.Final, "final"))
	}
	status := r.Status
	if status != "" {
		status = "HTTP " + status
	}
	network := strings.TrimSpace(r.Network + " " + r.ASN)
	first = append(first,
		row(locales.PageTitle(cx), r.Title), row(locales.Status(cx), status), row(locales.Categories(cx), strings.Join(r.Categories, ", ")),
		row(locales.Host(cx), r.Host), row(locales.IpAddress(cx), r.IP), row(locales.Network(cx), network), row(locales.Country(cx), r.Country), row(locales.Server(cx), r.Server),
		row(locales.Scanned(cx), kit.Time(cx, r.Started)), row(locales.Visibility(cx), visibilityText(cx, r.Public)))
	sections := []core.Node{d.picture(cx, r), ui.FormSection{Children: slices.DeleteFunc(first, func(n core.Node) bool { return n == nil })}}
	if len(r.Certificates) > 0 {
		var rows []core.Node
		for _, c := range r.Certificates {
			until := ""
			if !c.Until.IsZero() {
				until = locales.ValidUntil(cx, kit.Date(cx, c.Until, "yMMMd"))
			}
			rows = append(rows, ui.FormRow{Title: c.Subject, Detail: joined(c.Issuer, until), TestID: "certificate"})
		}
		sections = append(sections, ui.FormSection{Title: locales.Certificates(cx), Children: rows, TestID: "certificates"})
	}
	if len(r.Fetched) > 0 {
		sections = append(sections, ui.FormSection{Children: []core.Node{
			kit.Row(ui.FormRow{Title: locales.Requests(cx), Value: func() string { return kit.Count(cx, float64(len(r.Fetched))) }, OnPress: func() { d.push(route{scan: r.Scan, fetched: r.Fetched}) }, TestID: "requests"}),
		}})
	}
	return kit.Scroll(sections...)
}

// picture is the page as the scan saw it.
func (d *detail) picture(cx *core.Scope, r Report) core.Node {
	if r.Failed {
		return nil
	}
	shot := core.NewResource(cx, nil, func(ctx context.Context, _ struct{}, _ core.ResourceInfo) ([]byte, error) {
		return d.client.Screenshot(ctx, d.AccountID, r.ID, r.Screens[0])
	})
	well := core.Style{Width: core.Pct(100), Height: core.Pt(280), Padding: core.All(12), CornerRadius: ui.RadiusCard, Background: ui.ColorInset, Overflow: core.Hidden}
	return core.Group{
		kit.Trouble(cx, shot.Err, shot.Refetch),
		core.Dynamic(func(*core.Scope) core.Node {
			if data, ok := shot.Get(); ok && shot.Err() == nil {
				return core.View{Style: well, Children: []core.Node{ui.Image{Source: core.ImageSource{Data: data}, Label: locales.Screenshot(cx, host(r.Address)), ResizeMode: core.Contain, Style: core.Style{Width: core.Pct(100), Height: core.Pct(100)}, TestID: "picture"}}}
			}
			return core.View{Style: well}
		}),
	}
}

// fetchedPage lists what the scanned page asked for.
func (p *page) fetchedPage(cx *core.Scope, r route) base.NavPage {
	query := core.NewSignal(cx, "")
	// A page may ask for the same thing twice.
	type numbered struct {
		Fetched
		n int
	}
	all := make([]numbered, len(r.fetched))
	for i, f := range r.fetched {
		all[i] = numbered{f, i}
	}
	rows := func() []numbered {
		q := query.Get()
		return slices.DeleteFunc(slices.Clone(all), func(f numbered) bool { return !kit.Matches(q, f.Address, f.Type, f.Method) })
	}
	return kit.Page{Title: locales.Requests(cx), Back: func() { p.nav.Pop(1) }, TestID: "requests-page", Body: core.VStack(ui.FillRest,
		kit.Bar(kit.Search(cx, query, locales.SearchRequests(cx))),
		kit.Table[numbered]{TestID: "request", Label: locales.Requests(cx), Rows: rows, Key: func(f numbered) string { return strconv.Itoa(f.n) }, Empty: kit.Blank{Icon: lucide.SearchX, Title: locales.NoMatch(cx), TestID: "no-match"},
			Columns: []kit.Column[numbered]{
				{Title: locales.Address(cx), Flex: 4, Lines: 2, Text: func(f numbered) string { return f.Address }},
				{Title: locales.Method(cx), Width: 70, Text: func(f numbered) string { return f.Method }},
				{Title: locales.Type(cx), Flex: 1, Text: func(f numbered) string { return f.Type }},
				{Title: locales.Size(cx), Width: 80, End: true, Text: func(f numbered) string {
					if f.Size <= 0 {
						return ""
					}
					return kit.Bytes(cx, float64(f.Size))
				}},
				{Title: locales.Status(cx), Width: 70, Trailing: true, Text: func(f numbered) string {
					if f.Status == 0 {
						return locales.NoAnswer(cx)
					}
					return strconv.Itoa(f.Status)
				}},
			}})}.Screen(cx)
}

func joined(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}
